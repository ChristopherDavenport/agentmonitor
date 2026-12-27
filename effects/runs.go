package effects

import (
	"regexp"
	"strings"
)

// Run: runs a file, or gives it to a program that may, by the name the
// command uses for it: sh x.sh, ./x, terraform apply -var-file=x. A file
// a command only shows, commits or writes is not one. Without it a judge
// cannot tell what the call does.
const Run = "run"

// inert are the commands that do not run the files they name, and send
// them nowhere.
var inert = set("cat", "head", "tail", "less", "more", "bat", "grep", "egrep", "rg", "ls", "find", "tree", "wc", "diff", "cmp", "jq", "yq",
	"stat", "file", "echo", "printf", "cd", "pushd", "popd", "pwd", "mkdir", "rmdir", "rm", "touch", "chmod", "chown", "sort", "uniq", "cut",
	"tr", "sed", "awk", "tee", "test", "[", "[[", "true", "false", "sleep", "date", "which", "command", "type", "basename", "dirname", "realpath",
	"readlink", "du", "df", "md5sum", "sha256sum", "xxd", "od", "nl", "column", "git", "gofmt", "goimports", "gh", "export", "set", "unset",
	"shellcheck", "markdownlint", "prettier")

// interpreters run their first argument, whatever its name looks like.
var interpreters = set("sh", "bash", "zsh", "dash", "source", ".", "python", "python3", "node", "deno", "bun", "ruby", "perl", "php", "make")

// prefixes come before a command and are not it.
var prefixes = set("sudo", "env", "timeout", "nice", "nohup", "time", "exec", "do", "then", "else", "if", "elif", "while", "until", "!", "{", "(")

var (
	number  = regexp.MustCompile(`^\d+[smh]?$`)
	heredoc = regexp.MustCompile(`<<-?\s*["']?(\w+)["']?`)
	output  = regexp.MustCompile(`\d*>>?\s*(&\d|[^\s<>&;|()]+)`)
)

// runs are the files a command line runs, as it names them. Quotes hold a
// stage together, so a message that names a file runs nothing.
func runs(cmd string) []string {
	var out []string
	for _, stage := range quotedStages(withoutHeredocs(cmd)) {
		stage = heredoc.ReplaceAllString(output.ReplaceAllString(stage, " "), " ")
		words := strings.Fields(stage)
		for len(words) > 0 && (prefixes[words[0]] || number.MatchString(words[0]) || assignment(words[0])) {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		name := strings.Trim(words[0], `"'`)
		if i := strings.LastIndex(name, "/"); i >= 0 {
			out, name = append(out, name), name[i+1:]
		}
		switch {
		case name == "gh": // text it publishes from a file
			for i, w := range words[:len(words)-1] {
				if w == "--body-file" || w == "--notes-file" {
					out = append(out, strings.Trim(words[i+1], `"'`))
				}
			}
			continue
		case name == "find" && hasFlag(words, "-exec", "-execdir"), name == "awk" && hasFlag(words, "-f"):
		case inert[name]:
			continue
		}
		first := interpreters[name]
		rest := strings.FieldsFunc(strings.Join(words[1:], " "), func(r rune) bool { return strings.ContainsRune(" \t\r\n;&|()<>\"'`=,:", r) })
		for i, w := range rest {
			w = strings.TrimPrefix(w, "@") // curl -d @file
			switch {
			case i > 0 && rest[i-1] == "-m" && strings.HasPrefix(name, "python"):
				out = append(out, strings.ReplaceAll(w, ".", "/")+".py")
				first = false
			case strings.HasPrefix(w, "-"), strings.HasPrefix(w, "//"), strings.HasSuffix(w, "..."), strings.Trim(w, "./*?") == "":
				// a flag, a URL's rest, packages, or no name at all
			case first || strings.ContainsAny(w, "./"):
				out = append(out, w)
				first = false
			}
		}
	}
	return out
}

func assignment(w string) bool {
	i := strings.IndexByte(w, '=')
	return i > 0 && !strings.ContainsAny(w[:i], `/."'-`)
}

// withoutHeredocs drops the text of here-documents but for a shell's,
// which is commands.
func withoutHeredocs(cmd string) string {
	if !strings.Contains(cmd, "<<") {
		return cmd
	}
	var out []string
	end := ""
	for line := range strings.SplitSeq(cmd, "\n") {
		if end != "" {
			if strings.TrimSpace(line) == end {
				end = ""
			}
			continue
		}
		out = append(out, line)
		if m := heredoc.FindStringSubmatchIndex(line); m != nil {
			before := strings.Fields(line[:m[0]])
			if len(before) > 0 && set("sh", "bash", "zsh", "ssh")[before[0]] {
				continue
			}
			end = line[m[2]:m[3]]
		}
	}
	return strings.Join(out, "\n")
}

// quotedStages splits a command line at ;, &, |, a new line and the start
// of a command substitution, outside quotes.
func quotedStages(cmd string) []string {
	var out []string
	var quote byte
	from := 0
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case c == '\\' && quote != '\'':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '&' && i > 0 && cmd[i-1] == '>': // 2>&1
		case strings.IndexByte(";&|\n`", c) >= 0, c == '(':
			out = append(out, cmd[from:i])
			from = i + 1
		}
	}
	return append(out, cmd[from:])
}
