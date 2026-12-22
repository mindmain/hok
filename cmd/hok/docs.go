package main

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/cobra/doc"
)

//go:embed docs/*.md
var embeddedDocsFS embed.FS

type docTopic struct {
	name    string
	file    string
	summary string
}

var docTopics = []docTopic{
	{name: "cli", file: "docs/01_cli.md", summary: "Commands, flags, HOK_* env vars, precedence, and exit codes"},
	{name: "yaml", file: "docs/02_yaml.md", summary: "Flat resource graph, YAML formats, namespaces, and overlays"},
	{name: "drivers", file: "docs/03_drivers.md", summary: "Schemas and defaults for exec, subflow, step, branch, http, and direct"},
	{name: "expr", file: "docs/04_expr.md", summary: "Typed EvalEnv, built-in helpers, and custom func resources"},
	{name: "ops", file: "docs/05_ops.md", summary: "Server lifecycle, SIGHUP reload, health/metrics, Docker, and troubleshooting"},
}

func newDocsCmd() *cobra.Command {
	var listTopics bool
	var generateDir string

	cmd := &cobra.Command{
		Use:     "docs [topic]",
		Aliases: []string{"doc", "guide"},
		Short:   "Print embedded CLI documentation or generate Markdown reference files",
		Long: strings.TrimSpace(`
Display the offline operator and agent reference bundled directly inside the hok binary.
Pass an optional topic name (cli, yaml, drivers, expr, ops) to print one section,
use --list to view topics, or use --generate-dir to write deterministic Markdown docs
including Cobra command pages.
`),
		Example: strings.TrimSpace(`
  hok docs --list
  hok docs yaml
  hok docs > hok-guide.md
  hok docs --generate-dir ./docs/cli
`),
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if listTopics && (generateDir != "" || len(args) > 0) {
				return fmt.Errorf("--list cannot be combined with --generate-dir or a topic argument")
			}
			if generateDir != "" && len(args) > 0 {
				return fmt.Errorf("--generate-dir cannot be combined with a topic argument")
			}

			out := cmd.OutOrStdout()
			if listTopics {
				for _, t := range docTopics {
					if _, err := fmt.Fprintf(out, "%-8s  %s\n", t.name, t.summary); err != nil {
						return err
					}
				}
				return nil
			}

			if generateDir != "" {
				if err := generateCLIDocs(generateDir); err != nil {
					return err
				}
				_, err := fmt.Fprintf(out, "generated CLI docs in %s\n", generateDir)
				return err
			}

			if len(args) == 0 {
				guide, err := buildCombinedGuide()
				if err != nil {
					return err
				}
				_, err = fmt.Fprint(out, guide)
				return err
			}

			topicName := strings.ToLower(strings.TrimSpace(args[0]))
			for _, t := range docTopics {
				if t.name == topicName {
					data, err := embeddedDocsFS.ReadFile(t.file)
					if err != nil {
						return fmt.Errorf("read embedded doc %q: %w", t.file, err)
					}
					_, err = out.Write(data)
					return err
				}
			}
			return fmt.Errorf("unknown docs topic %q (available: %s)", args[0], availableTopicNames())
		},
	}

	f := cmd.Flags()
	f.BoolVar(&listTopics, "list", false, "list available embedded documentation topics")
	f.StringVar(&generateDir, "generate-dir", "", "write GUIDE.md and commands/hok*.md to directory")
	return cmd
}

func availableTopicNames() string {
	names := make([]string, len(docTopics))
	for i, t := range docTopics {
		names[i] = t.name
	}
	return strings.Join(names, ", ")
}

func buildCombinedGuide() (string, error) {
	var b strings.Builder
	b.WriteString("# hok CLI Guide\n\n")
	b.WriteString("This reference is embedded inside the `hok` binary (`hok docs`) and generated to `docs/cli/GUIDE.md`.\n\n")
	b.WriteString("## Topics\n\n")
	for _, t := range docTopics {
		fmt.Fprintf(&b, "- `%s`: %s\n", t.name, t.summary)
	}
	for _, t := range docTopics {
		data, err := embeddedDocsFS.ReadFile(t.file)
		if err != nil {
			return "", fmt.Errorf("read embedded doc %q: %w", t.file, err)
		}
		b.WriteString("\n---\n\n")
		b.Write(data)
		if len(data) == 0 || data[len(data)-1] != '\n' {
			b.WriteByte('\n')
		}
	}
	return b.String(), nil
}

func generateCLIDocs(dir string) error {
	commandsDir := filepath.Join(dir, "commands")
	if err := os.MkdirAll(commandsDir, 0o750); err != nil {
		return fmt.Errorf("create docs directory %q: %w", commandsDir, err)
	}

	guide, err := buildCombinedGuide()
	if err != nil {
		return err
	}
	guidePath := filepath.Join(dir, "GUIDE.md")
	if err := os.WriteFile(guidePath, []byte(guide), 0o600); err != nil {
		return fmt.Errorf("write %q: %w", guidePath, err)
	}

	fresh := newRootCmd()
	if err := doc.GenMarkdownTree(fresh, commandsDir); err != nil {
		return fmt.Errorf("generate cobra markdown tree: %w", err)
	}
	return nil
}
