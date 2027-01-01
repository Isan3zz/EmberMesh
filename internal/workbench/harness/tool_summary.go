package harness

import (
	"encoding/json"
	"strings"
)

// ToolSummary holds normalized, human-readable metadata for a single tool invocation
// extracted from raw Claude / Codex / ACP tool payloads.
type ToolSummary struct {
	Kind         string // "shell" | "read" | "write" | "edit" | "search" | "web" | "mcp" | "tool"
	ToolName     string
	InputSummary string
	RawInput     string
}

// SummarizeToolCall normalizes any Claude, Codex, or ACP tool call into a semantic
// category, concise single-line target summary (never raw escaped JSON), and clean
// expandable preview text.
func SummarizeToolCall(rawName, acpKind, mcpServer string, rawInput any) ToolSummary {
	name := strings.TrimSpace(rawName)
	args := decodeToolArgsMap(rawInput)
	kind := classifyToolKind(name, acpKind, mcpServer, args)

	summary := extractToolTarget(kind, name, args)
	if summary == "" && strings.HasPrefix(strings.ToLower(name), "file ") {
		summary = compactToolPath(strings.TrimSpace(name[5:]))
	}
	if summary == "" && args == nil {
		if s, ok := rawInput.(string); ok {
			trimmed := strings.TrimSpace(s)
			if trimmed != "" && !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
				summary = trimmed
			}
		}
	}
	pretty := formatToolDetailInput(kind, name, summary, args, rawInput)

	return ToolSummary{
		Kind:         kind,
		ToolName:     name,
		InputSummary: TruncatePreview(collapseSingleLine(summary), 140),
		RawInput:     TruncatePreview(pretty, MaxToolPreviewBytes),
	}
}

func decodeToolArgsMap(raw any) map[string]any {
	switch v := raw.(type) {
	case nil:
		return nil
	case map[string]any:
		return v
	case string:
		trimmed := strings.TrimSpace(v)
		if !strings.HasPrefix(trimmed, "{") {
			return nil
		}
		var m map[string]any
		if json.Unmarshal([]byte(trimmed), &m) == nil {
			return m
		}
	case json.RawMessage:
		var m map[string]any
		if json.Unmarshal(v, &m) == nil {
			return m
		}
	}
	return nil
}

func classifyToolKind(name, acpKind, mcpServer string, args map[string]any) string {
	switch strings.ToLower(strings.TrimSpace(acpKind)) {
	case "execute":
		return "shell"
	case "read":
		return "read"
	case "edit", "delete", "move":
		if hasAnyKey(args, "Content", "content") && !hasAnyKey(args, "Target", "old_string", "Edits") {
			return "write"
		}
		return "edit"
	case "search":
		return "search"
	case "fetch":
		return "web"
	}
	low := strings.ToLower(strings.TrimSpace(name))
	switch {
	case hasAnyKey(args, "CommandLine", "command", "cmd") || strings.Contains(low, "bash") ||
		strings.Contains(low, "command") || strings.Contains(low, "shell") || strings.Contains(low, "exec"):
		return "shell"
	case strings.Contains(low, "write") || strings.Contains(low, "create_file"):
		return "write"
	case strings.Contains(low, "edit") || strings.Contains(low, "patch") || strings.Contains(low, "filechange") ||
		strings.Contains(low, "replace"):
		return "edit"
	case strings.Contains(low, "read") || strings.Contains(low, "view_file") || strings.Contains(low, "list_dir") || low == "ls":
		return "read"
	case strings.Contains(low, "grep") || strings.Contains(low, "glob") || strings.Contains(low, "find") ||
		strings.Contains(low, "codegraph") || strings.Contains(low, "search_code"):
		return "search"
	case strings.Contains(low, "web") || strings.Contains(low, "fetch") || strings.Contains(low, "url") || hasAnyKey(args, "url", "URL"):
		return "web"
	case hasAnyKey(args, "Content", "content") && !hasAnyKey(args, "Target", "old_string", "Edits"):
		return "write"
	case hasAnyKey(args, "Target", "Replacement", "old_string", "new_string", "Edits", "changes"):
		return "edit"
	case hasAnyKey(args, "Path", "file_path", "filePath", "filepath", "path", "TargetFile", "target_file", "TargetPath", "target_path", "AbsolutePath"):
		return "read"
	case mcpServer != "":
		return "mcp"
	default:
		return "tool"
	}
}

func extractToolTarget(kind, name string, args map[string]any) string {
	switch kind {
	case "shell":
		if cmd := firstStringVal(args, "CommandLine", "command", "cmd"); cmd != "" {
			return cmd
		}
		return name
	case "read", "write", "edit":
		if p := extractPathFromArgs(args); p != "" {
			return compactToolPath(p)
		}
		if strings.HasPrefix(strings.ToLower(name), "file ") {
			return compactToolPath(strings.TrimSpace(name[5:]))
		}
		return ""
	case "search":
		q := firstStringVal(args, "pattern", "Pattern", "query", "Query", "regex")
		p := compactToolPath(firstStringVal(args, "path", "Path", "SearchPath", "directory"))
		if q != "" && p != "" {
			return q + " · " + p
		}
		if q != "" {
			return q
		}
		return p
	case "web":
		if q := firstStringVal(args, "query", "Query", "url", "URL"); q != "" {
			return q
		}
	}
	return firstStringVal(args, "toolSummary", "summary", "query", "Query", "path", "Path", "file_path", "url", "name", "title", "id")
}

func formatToolDetailInput(kind, name, summary string, args map[string]any, rawInput any) string {
	switch kind {
	case "shell":
		if cmd := firstStringVal(args, "CommandLine", "command", "cmd"); cmd != "" {
			if cwd := firstStringVal(args, "Cwd", "cwd", "workdir"); cwd != "" {
				return "$ " + cmd + "\n(" + cwd + ")"
			}
			return "$ " + cmd
		}
	case "write":
		var b strings.Builder
		if p := extractPathFromArgs(args); p != "" {
			b.WriteString(p)
		} else if summary != "" {
			b.WriteString(summary)
		}
		if content := firstStringVal(args, "Content", "content", "CodeContent"); content != "" {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(content)
		}
		if b.Len() > 0 {
			return b.String()
		}
	case "edit":
		var b strings.Builder
		if p := extractPathFromArgs(args); p != "" {
			b.WriteString(p)
		} else if summary != "" {
			b.WriteString(summary)
		}
		if repl := firstStringVal(args, "Replacement", "new_string", "diff", "patch"); repl != "" {
			if b.Len() > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(repl)
		}
		if b.Len() > 0 {
			return b.String()
		}
	}
	if len(args) > 0 {
		if b, err := json.MarshalIndent(args, "", "  "); err == nil {
			return string(b)
		}
	}
	if s, ok := rawInput.(string); ok {
		return strings.TrimSpace(s)
	}
	if summary != "" {
		return summary
	}
	return name
}

// FormatToolOutput unwraps common JSON-wrapped tool outputs (e.g. {"output":"..."} or stdout/stderr)
// into clean human-readable text.
func FormatToolOutput(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") {
		return trimmed
	}
	var m map[string]any
	if json.Unmarshal([]byte(trimmed), &m) != nil || len(m) == 0 {
		return trimmed
	}
	if out := firstStringVal(m, "output", "aggregatedOutput", "stdout", "result", "content", "text", "error", "message"); out != "" {
		if stderr := firstStringVal(m, "stderr"); stderr != "" && stderr != out {
			return strings.TrimSpace(out) + "\n" + strings.TrimSpace(stderr)
		}
		return strings.TrimSpace(out)
	}
	if b, err := json.MarshalIndent(m, "", "  "); err == nil {
		return string(b)
	}
	return trimmed
}

func extractPathFromArgs(args map[string]any) string {
	if p := firstStringVal(args, "Path", "file_path", "filePath", "filepath", "path", "TargetFile", "target_file", "TargetPath", "target_path", "AbsolutePath", "file"); p != "" {
		return p
	}
	if changes, ok := args["changes"].([]any); ok && len(changes) > 0 {
		if cm, ok := changes[0].(map[string]any); ok {
			if p := firstStringVal(cm, "path", "file", "file_path", "filePath"); p != "" {
				return p
			}
		}
	}
	return ""
}

func compactToolPath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	clean := strings.ReplaceAll(p, "\\", "/")
	parts := strings.Split(clean, "/")
	var nonEmpty []string
	for _, seg := range parts {
		if seg != "" {
			nonEmpty = append(nonEmpty, seg)
		}
	}
	if len(nonEmpty) <= 3 {
		return strings.Join(nonEmpty, "/")
	}
	return strings.Join(nonEmpty[len(nonEmpty)-2:], "/")
}

func firstStringVal(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func hasAnyKey(m map[string]any, keys ...string) bool {
	if m == nil {
		return false
	}
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func collapseSingleLine(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
}
