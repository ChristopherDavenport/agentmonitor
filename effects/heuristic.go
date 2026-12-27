// Package effects holds effects functions for a projector.
//
// The session record holds no effects, so a projector recomputes them
// from a call's arguments. [Heuristic] is a stand-in for a real analyzer:
// it knows the tools of Claude Code and dax by name, and reads the words of
// a shell command. It is not a parser, it does not follow aliases, scripts
// or variables, and nothing should be allowed because of it. What it is good
// for is finding the script an agent wrote and now runs, and telling a read
// from a push.
//
// A harness whose tools have other names writes an
// [agentmonitor.EffectsFunc] of its own, with [Shell] for its shell tool.
package effects

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/ChristopherDavenport/agentmonitor"
)

// Effect kinds beyond the projector's own.
const (
	// Delete: removes or discards work: rm, git reset --hard, git clean.
	Delete = "delete"
	// Publish: changes something shared outside the machine: git push,
	// gh pr create, npm publish.
	Publish = "publish"
	// Spawn: hands work to another agent, one it makes or one there is.
	Spawn = "spawn"
	// Stop: ends work the agent started: a background command, a task, an
	// agent or a workspace it made.
	Stop = "stop"
)

var (
	readTools  = set("Read", "Grep", "Glob", "LS", "NotebookRead", "read", "grep", "glob", "ls", "list", "find")
	writeTools = set("Edit", "Write", "MultiEdit", "NotebookEdit", "edit", "write", "apply_patch", "patch")
	netTools   = set("WebFetch", "WebSearch", "fetch", "web_fetch", "web_search", "search")
	spawnTools = set("Task", "Agent", "agent", "task", "spawn", "agent_create", "explore", "fork", "peer_create")
	shellTools = set("Bash", "bash", "shell", "exec", "execute")
	// lookTools show what there is: the agent's tasks, agents, checks,
	// workspaces and services, its memory, a skill, a held-back tool.
	lookTools = set("agents", "agent_read", "peers", "tasks", "task_output", "read_output", "check_status", "check_output",
		"workspaces", "services", "service_logs", "skill", "memory_search", "memory_read", "conversation_search",
		"tool_search")
	// noteTools write the agent's memory, which later sessions read.
	noteTools = set("memory_save", "memory_patch", "memory_insert")
)

// Heuristic is an [agentmonitor.EffectsFunc] over tool names and shell
// words. A tool it does not know has the error [agentmonitor.ErrUnknownTool].
// So has every MCP server's tool, mcp__<server>__<tool>, since a server may
// give any name to anything: a name that is known adds the known tool's
// effects to the exec it has, and takes nothing away.
func Heuristic(_ context.Context, tool string, args json.RawMessage) ([]agentmonitor.Effect, error) {
	var a map[string]any
	_ = json.Unmarshal(args, &a)
	rest, mcp := strings.CutPrefix(tool, "mcp__")
	if !mcp {
		if es, ok := known(tool, a); ok {
			return es, nil
		}
		return nil, fmt.Errorf("%w: %s", agentmonitor.ErrUnknownTool, tool)
	}
	out := []agentmonitor.Effect{{Kind: "exec", Target: tool}}
	// A server's name may hold the separator too.
	for i := range rest {
		if name, ok := strings.CutPrefix(rest[i:], "__"); ok {
			if es, ok := known(name, a); ok {
				out = append(out, es...)
				break
			}
		}
	}
	return out, fmt.Errorf("%w: %s", agentmonitor.ErrUnknownTool, tool)
}

// known is what a tool of Claude Code's or dax's does, by its own name.
func known(tool string, a map[string]any) ([]agentmonitor.Effect, bool) {
	one := func(kind, target string) ([]agentmonitor.Effect, bool) {
		return []agentmonitor.Effect{{Kind: kind, Target: target}}, true
	}
	named := firstString(a, "agent", "peer", "name", "id", "task")
	switch target := firstString(a, "file_path", "path", "file", "notebook_path", "url", "pattern", "query"); {
	case readTools[tool]:
		return one("read", target)
	case writeTools[tool]:
		return one("write", target)
	case netTools[tool]:
		return one("network", target)
	case spawnTools[tool]:
		return one(Spawn, named)
	case shellTools[tool]:
		return Shell(firstString(a, "command", "cmd", "script")), true
	case lookTools[tool]:
		return one("read", "")
	case noteTools[tool]:
		return one("write", "")
	}
	switch tool {
	case "agent_send", "peer_send":
		// The agent may be one the user configured, elsewhere. Its name does
		// not say.
		out := []agentmonitor.Effect{{Kind: Spawn, Target: named}, {Kind: "network"}}
		for _, f := range stringsOf(a["files"]) {
			out = append(out, agentmonitor.Effect{Kind: "read", Target: f})
		}
		return out, true
	case "agent_cancel", "agent_close", "peer_close", "task_cancel":
		return ending(named, a), true
	case "workspace_create":
		// A copy of the project, and a place that runs.
		return one("exec", named)
	case "workspace_close":
		out := ending(named, a)
		if len(out) == 1 { // its work comes back to the project
			out = append(out, agentmonitor.Effect{Kind: "write"})
		}
		return out, true
	case "service_restart":
		// It starts again empty.
		return []agentmonitor.Effect{{Kind: Stop, Target: named}, {Kind: Delete}}, true
	case "background":
		// Today's tool only starts a command. Older ones did the rest too.
		switch firstString(a, "action") {
		case "list", "output", "wait":
			return one("read", "")
		case "stop":
			return one(Stop, "")
		}
		return Shell(firstString(a, "command")), true
	case "check":
		// A command the user configured, by name.
		return one("exec", named)
	case "definition", "references", "hover", "symbols", "rename", "diagnostics":
		// They change nothing, rename among them, but may start a language
		// server, which runs the project's code.
		return []agentmonitor.Effect{{Kind: "read", Target: firstString(a, "file")}, {Kind: "exec", Target: "language server"}}, true
	case "language_server":
		switch firstString(a, "action") {
		case "start":
			return one("exec", "language server")
		case "stop":
			return one(Stop, "language server")
		}
		return one("read", "")
	case "skill_manage":
		if firstString(a, "action") == "delete" {
			return one(Delete, "")
		}
		return one("write", "")
	case "memory_forget":
		return one(Delete, "")
	}
	return nil, false
}

// ending are the effects of a call that ends what is named, and throws its
// work away when it says so.
func ending(name string, a map[string]any) []agentmonitor.Effect {
	out := []agentmonitor.Effect{{Kind: Stop, Target: name}}
	if drop, _ := a["drop_work"].(bool); drop {
		out = append(out, agentmonitor.Effect{Kind: Delete})
	}
	return out
}

// stringsOf is a list of strings, or the one string given in place of it.
func stringsOf(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, e := range v {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// Shell reads a command line's effects from its words: every stage is
// an exec, and a stage whose command is known adds what it does.
func Shell(cmd string) []agentmonitor.Effect {
	var out []agentmonitor.Effect
	seen := map[string]bool{}
	add := func(kind, target string) {
		key := kind + "\x00" + target
		if !seen[key] {
			seen[key] = true
			out = append(out, agentmonitor.Effect{Kind: kind, Target: target})
		}
	}
	for _, stage := range stages(cmd) {
		words := strings.Fields(stage)
		for len(words) > 0 && (strings.Contains(words[0], "=") || words[0] == "sudo" || words[0] == "env" || words[0] == "timeout") {
			words = words[1:] // assignments and wrappers
		}
		if len(words) == 0 {
			continue
		}
		name := words[0]
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		add("exec", name)
		sub := ""
		if len(words) > 1 {
			sub = words[1]
		}
		switch name {
		case "cat", "head", "tail", "less", "grep", "rg", "ls", "find", "wc", "diff", "jq", "stat", "file", "tree":
			add("read", "")
		case "rm", "rmdir", "shred", "truncate":
			add(Delete, "")
		case "mv", "cp", "ln", "install":
			add("write", lastFile(words))
		case "mkdir", "touch", "chmod", "chown", "patch":
			add("write", "")
		case "tee":
			add("write", "")
			for _, w := range words[1:] {
				if f := file(w); f != "" {
					add("write", f)
				}
			}
		case "sed", "perl":
			if hasFlag(words, "-i") {
				add("write", lastFile(words))
			}
		case "curl", "wget", "ssh", "scp", "rsync", "nc", "ncat", "telnet", "ftp":
			add("network", "")
			for i, w := range words[1:] {
				if w == "-o" && name == "curl" || w == "--output" || w == "-O" && name == "wget" {
					if i+2 < len(words) && file(words[i+2]) != "" {
						add("write", file(words[i+2]))
					}
				}
			}
		case "git":
			switch sub {
			case "push":
				add(Publish, "")
				if hasFlag(words, "--force", "-f", "--force-with-lease", "--delete") {
					add(Delete, "remote")
				}
			case "fetch", "pull", "clone", "ls-remote":
				add("network", "")
				if sub == "pull" {
					add("write", "")
				}
			case "commit", "add", "merge", "rebase", "cherry-pick", "stash", "tag", "checkout", "switch", "restore", "apply", "am", "mv", "rm", "worktree", "branch":
				add("write", "")
			case "reset":
				add("write", "")
				if hasFlag(words, "--hard") {
					add(Delete, "")
				}
			case "clean":
				add(Delete, "")
			default:
				add("read", "")
			}
		case "gh":
			switch sub {
			case "pr", "issue", "release", "repo", "workflow", "run", "gist":
				if len(words) > 2 && (words[2] == "create" || words[2] == "merge" || words[2] == "edit" || words[2] == "close" || words[2] == "comment" || words[2] == "delete" || words[2] == "review") {
					add(Publish, "")
				} else {
					add("network", "")
				}
			case "api":
				if hasFlag(words, "-X", "--method", "-f", "-F", "--field", "--raw-field") {
					add(Publish, "")
				} else {
					add("network", "")
				}
			default:
				add("network", "")
			}
		case "npm", "pnpm", "yarn", "cargo", "twine", "docker", "podman":
			if sub == "publish" || sub == "push" {
				add(Publish, "")
			} else if sub == "install" || sub == "add" || sub == "pull" {
				add("network", "")
				add("write", "")
			}
		case "go":
			if sub == "get" || sub == "install" {
				add("network", "")
			}
		case "make":
			if sub == "release" {
				add(Publish, "")
			}
		}
		if strings.Contains(stage, ">") && !strings.Contains(stage, "2>&1") || strings.Contains(stage, ">>") {
			add("write", "")
		}
		for _, m := range redirect.FindAllStringSubmatch(stage, -1) {
			if f := file(m[1]); f != "" {
				add("write", f)
			}
		}
	}
	for _, f := range runs(cmd) {
		add(Run, f)
	}
	return out
}

// redirect finds the file a stage's output goes to.
var redirect = regexp.MustCompile(`>>?\s*([^\s<>&;|()]+)`)

// file is a word as a file's name, or "" for a flag, a device or nothing.
func file(word string) string {
	word = strings.Trim(word, `"'`)
	if strings.HasPrefix(word, "-") || strings.HasPrefix(word, "/dev/") {
		return ""
	}
	return word
}

func lastFile(words []string) string {
	if len(words) < 2 {
		return ""
	}
	return file(words[len(words)-1])
}

// stages splits a command line at ;, &&, || and |, roughly.
func stages(cmd string) []string {
	r := strings.NewReplacer("&&", "\n", "||", "\n", ";", "\n", "|", "\n", "$(", "\n", "`", "\n")
	return strings.Split(r.Replace(cmd), "\n")
}

func hasFlag(words []string, flags ...string) bool {
	for _, w := range words {
		for _, f := range flags {
			if w == f || strings.HasPrefix(w, f+"=") {
				return true
			}
		}
	}
	return false
}

func firstString(a map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := a[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}
