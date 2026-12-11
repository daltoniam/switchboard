package diagram

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// filePlaceholder in an open command is replaced with the PNG's path.
const filePlaceholder = "{file}"

// SystemOpener opens files with the desktop's default app or a configured
// command.
type SystemOpener struct {
	goos  string
	start func(name string, args []string) error
}

// NewSystemOpener returns an Opener for the current operating system.
func NewSystemOpener() *SystemOpener {
	return &SystemOpener{goos: runtime.GOOS, start: startDetached}
}

// Open starts the viewer and returns without waiting for it to exit.
func (o *SystemOpener) Open(_ context.Context, path, command string) error {
	name, args, err := OpenCommand(o.goos, path, command)
	if err != nil {
		return err
	}
	if err := o.start(name, args); err != nil {
		return fmt.Errorf("open %s with %s: %w", path, name, err)
	}
	return nil
}

// OpenCommand returns the program and arguments that open path. A non-empty
// override is split like a shell command line; path replaces any {file}
// placeholder or is appended as the last argument.
func OpenCommand(goos, path, override string) (string, []string, error) {
	if strings.TrimSpace(override) != "" {
		parts, err := splitCommand(goos, override)
		if err != nil {
			return "", nil, err
		}
		replaced := false
		for i, part := range parts {
			if strings.Contains(part, filePlaceholder) {
				parts[i] = strings.ReplaceAll(part, filePlaceholder, path)
				replaced = true
			}
		}
		if !replaced {
			parts = append(parts, path)
		}
		return parts[0], parts[1:], nil
	}
	switch goos {
	case "darwin":
		return "open", []string{path}, nil
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", path}, nil
	default:
		return "xdg-open", []string{path}, nil
	}
}

// SplitCommand splits a command line into words. Single and double quotes
// group words; a backslash escapes the next character outside single quotes.
func SplitCommand(s string) ([]string, error) {
	return splitCommand(runtime.GOOS, s)
}

func splitCommand(goos, s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	var quote rune
	escaped := false
	chars := []rune(s)
	for index := 0; index < len(chars); index++ {
		r := chars[index]
		if goos == "windows" && r == '\\' && quote != '\'' {
			end := index + 1
			for end < len(chars) && chars[end] == '\\' {
				end++
			}
			count := end - index
			if end < len(chars) && chars[end] == '"' {
				cur.WriteString(strings.Repeat(`\`, count/2))
				if count%2 != 0 {
					cur.WriteRune('"')
					end++
				}
			} else {
				cur.WriteString(strings.Repeat(`\`, count))
			}
			inWord = true
			index = end - 1
			continue
		}
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case r == '\\' && quote != '\'' && goos != "windows":
			if quote == '"' && (index+1 == len(chars) || !strings.ContainsRune("\"\\$`\n", chars[index+1])) {
				cur.WriteRune(r)
			} else {
				escaped = true
			}
			inWord = true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inWord = true
		case r == ' ' || r == '\t' || r == '\n':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, errors.New("open command has an unterminated quote or escape")
	}
	if inWord {
		words = append(words, cur.String())
	}
	if len(words) == 0 {
		return nil, errors.New("open command is empty")
	}
	return words, nil
}

func startDetached(name string, args []string) error {
	cmd := exec.Command(name, args...) // #nosec G204 -- the system opener or the command the local user configured
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
