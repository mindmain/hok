package engine

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/mindmain/hok/pkg/compiler"
	"github.com/mindmain/hok/pkg/spi"
)

type hopBudget struct {
	hops    int
	maxHops int
}

func (e *Engine) executeRun(
	ctx context.Context,
	snap *compiler.Snapshot,
	rt spi.CompiledTrigger,
	runID string,
	trigger spi.TriggerData,
) spi.RunOutcome {
	start := time.Now()
	maxHops := rt.ConcurrencyPolicy().MaxHops
	if maxHops <= 0 {
		maxHops = DefaultMaxHops
	}

	if e.dryRun {
		ctx = spi.WithDryRun(ctx, true)
	}

	budget := &hopBudget{maxHops: maxHops}
	state := &spi.RunState{
		RunID:   runID,
		Trigger: trigger,
		Env:     maps.Clone(e.env),
		Steps:   make(map[string]spi.StepResult),
		DryRun:  e.dryRun,
	}
	state.Actions = &runActionInvoker{
		engine:  e,
		snap:    snap,
		routeID: rt.ID(),
		state:   state,
		budget:  budget,
		depth:   0,
	}

	e.emit(ctx, spi.RunEvent{
		Type:    spi.EventRunStarted,
		RunID:   runID,
		RouteID: rt.ID(),
	})

	err := e.runGraph(ctx, snap, rt.ID(), rt.EntryNodeRef(), state, budget)
	duration := time.Since(start)
	outcome := spi.RunOutcome{
		RunID:    runID,
		RouteID:  rt.ID(),
		Curr:     state.Curr,
		Steps:    maps.Clone(state.Steps),
		Hops:     budget.hops,
		Err:      err,
		Duration: duration,
	}

	if err != nil {
		e.emit(ctx, spi.RunEvent{
			Type:     spi.EventRunFailed,
			RunID:    runID,
			RouteID:  rt.ID(),
			Hops:     budget.hops,
			Duration: duration,
			Err:      err,
		})
	} else {
		e.emit(ctx, spi.RunEvent{
			Type:     spi.EventRunCompleted,
			RunID:    runID,
			RouteID:  rt.ID(),
			Hops:     budget.hops,
			Duration: duration,
		})
	}
	return outcome
}

func (e *Engine) runGraph(
	ctx context.Context,
	snap *compiler.Snapshot,
	routeID spi.QualifiedID,
	entryRef spi.QualifiedID,
	state *spi.RunState,
	budget *hopBudget,
) error {
	current := entryRef
	pendingFailure := false
	pendingCode := 0
	var pendingErr error
	var failedNode spi.QualifiedID

	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("run %s canceled: %w", state.RunID, err)
		}

		budget.hops++
		if budget.hops > budget.maxHops {
			return fmt.Errorf("%w: %d exceeds limit %d", spi.ErrMaxHopsExceeded, budget.hops, budget.maxHops)
		}
		state.Hops = budget.hops

		node, ok := snap.Node(current)
		if !ok {
			return fmt.Errorf("node %s not found in snapshot", current)
		}

		nodeStart := time.Now()
		tr, err := node.Run(ctx, state)
		e.emit(ctx, spi.RunEvent{
			Type:     spi.EventNodeExecuted,
			RunID:    state.RunID,
			RouteID:  routeID,
			NodeID:   node.ID(),
			Hops:     budget.hops,
			ExitCode: tr.ActionCode,
			Duration: time.Since(nodeStart),
			Err:      err,
		})
		if err != nil {
			return fmt.Errorf("node %s: %w", node.ID(), err)
		}

		if tr.ActionFailed {
			pendingFailure = true
			pendingCode = tr.ActionCode
			pendingErr = tr.ActionErr
			failedNode = node.ID()
		} else if node.Kind() == spi.KindBranch && pendingFailure {
			if tr.HandledFailure {
				pendingFailure = false
				pendingCode = 0
				pendingErr = nil
				failedNode = spi.QualifiedID{}
			} else {
				return formatUnhandledActionError(failedNode, pendingCode, pendingErr)
			}
		}

		if tr.Terminal {
			if pendingFailure {
				return formatUnhandledActionError(failedNode, pendingCode, pendingErr)
			}
			return nil
		}

		nextNode, ok := snap.Node(tr.Next)
		if !ok {
			return fmt.Errorf("next node %s not found in snapshot", tr.Next)
		}
		if pendingFailure && nextNode.Kind() != spi.KindBranch {
			return formatUnhandledActionError(failedNode, pendingCode, pendingErr)
		}
		current = tr.Next
	}
}

func formatUnhandledActionError(nodeID spi.QualifiedID, code int, err error) error {
	if err != nil {
		return fmt.Errorf("%w: node %s exit code %d: %w", spi.ErrActionFailed, nodeID, code, err)
	}
	return fmt.Errorf("%w: node %s exit code %d", spi.ErrActionFailed, nodeID, code)
}

type runActionInvoker struct {
	engine  *Engine
	snap    *compiler.Snapshot
	routeID spi.QualifiedID
	state   *spi.RunState
	budget  *hopBudget
	depth   int
}

func (inv *runActionInvoker) InvokeAction(ctx context.Context, actionID spi.QualifiedID, inputs map[string]any) (spi.ActionResult, error) {
	act, ok := inv.snap.Action(actionID)
	if !ok {
		return spi.ActionResult{Code: -1}, fmt.Errorf("action %s not found in snapshot", actionID)
	}

	start := time.Now()
	res, err := act.Execute(ctx, spi.ActionInput{
		Inputs:  maps.Clone(inputs),
		Env:     maps.Clone(inv.state.Env),
		EvalEnv: inv.state.EvalEnv(actionID.Namespace),
		RunID:   inv.state.RunID,
		DryRun:  inv.state.DryRun,
		Subflow: inv,
	})
	evErr := err
	if evErr == nil {
		evErr = res.Err
	}
	inv.engine.emit(ctx, spi.RunEvent{
		Type:     spi.EventActionExecuted,
		RunID:    inv.state.RunID,
		RouteID:  inv.routeID,
		ActionID: actionID,
		Hops:     inv.budget.hops,
		ExitCode: res.Code,
		Duration: time.Since(start),
		Err:      evErr,
	})
	return res, err
}

func (inv *runActionInvoker) RunSubflow(ctx context.Context, req spi.SubflowRequest) (spi.SubflowResult, error) {
	if inv.depth >= inv.engine.maxSubflowDepth {
		return spi.SubflowResult{}, fmt.Errorf("%w: limit %d", spi.ErrMaxSubflowDepth, inv.engine.maxSubflowDepth)
	}

	childState := &spi.RunState{
		RunID:   inv.state.RunID,
		Trigger: inv.state.Trigger,
		Env:     maps.Clone(inv.state.Env),
		Inputs:  maps.Clone(req.Inputs),
		Steps:   make(map[string]spi.StepResult),
		DryRun:  inv.state.DryRun,
	}
	childState.Actions = &runActionInvoker{
		engine:  inv.engine,
		snap:    inv.snap,
		routeID: inv.routeID,
		state:   childState,
		budget:  inv.budget,
		depth:   inv.depth + 1,
	}

	if err := inv.engine.runGraph(ctx, inv.snap, inv.routeID, req.EntryRef, childState, inv.budget); err != nil {
		return spi.SubflowResult{}, err
	}

	return spi.SubflowResult{
		FinalEnv: childState.EvalEnv(req.EntryRef.Namespace),
		Curr:     childState.Curr,
	}, nil
}
