// Package hostedit adds and removes [[experiment]] entries in host.toml as
// text, so every comment and the rest of the file stay exactly as Jason
// wrote them. Each result is parsed and validated before it's returned.
package hostedit

import (
	"bytes"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/jasonrdsouza/gantry/launch/internal/hostcfg"
)

const header = "[[experiment]]"

// Add appends an [[experiment]] entry. Branch "main" (the default) and
// public = false are written out anyway, so the entry says what it does.
func Add(src []byte, e hostcfg.Experiment) ([]byte, error) {
	h, err := hostcfg.Parse(src)
	if err != nil {
		return nil, fmt.Errorf("host.toml is invalid before the edit:\n%v", err)
	}
	if e.Branch == "" {
		e.Branch = "main"
	}
	for _, x := range h.Experiments {
		if x.Repo == e.Repo && x.Path == e.Path && x.Branch == e.Branch {
			return nil, fmt.Errorf("host.toml already has %s", Source(x))
		}
	}
	var b bytes.Buffer
	b.Write(bytes.TrimRight(src, "\n"))
	b.WriteString("\n\n" + header + "\n")
	fmt.Fprintf(&b, "repo = %s\n", strconv.Quote(e.Repo))
	if e.Path != "" {
		fmt.Fprintf(&b, "path = %s\n", strconv.Quote(e.Path))
	}
	fmt.Fprintf(&b, "branch = %s\n", strconv.Quote(e.Branch))
	fmt.Fprintf(&b, "public = %t\n", e.Public)
	out := b.Bytes()
	if after, err := hostcfg.Parse(out); err != nil {
		return nil, fmt.Errorf("the new entry is invalid:\n%v", err)
	} else if len(after.Experiments) != len(h.Experiments)+1 {
		return nil, fmt.Errorf("internal error: the entry didn't parse as a new experiment")
	}
	return out, nil
}

// Remove deletes the one entry that name refers to: the last element of
// its path (or of its repo, for an experiment at a repo's root), which is
// normally the experiment's name, or its full path. Comment lines directly
// above the entry go with it.
func Remove(src []byte, name string) ([]byte, hostcfg.Experiment, error) {
	h, err := hostcfg.Parse(src)
	if err != nil {
		return nil, hostcfg.Experiment{}, fmt.Errorf("host.toml is invalid before the edit:\n%v", err)
	}
	var match []int
	for i, x := range h.Experiments {
		base := path.Base(x.Repo)
		if x.Path != "" {
			base = path.Base(x.Path)
		}
		if name == base || (x.Path != "" && name == x.Path) {
			match = append(match, i)
		}
	}
	switch {
	case len(match) == 0:
		var have []string
		for _, x := range h.Experiments {
			have = append(have, "  "+Source(x))
		}
		return nil, hostcfg.Experiment{}, fmt.Errorf("no experiment named %q in host.toml; it has:\n%s", name, strings.Join(have, "\n"))
	case len(match) > 1:
		var have []string
		for _, i := range match {
			have = append(have, "  "+Source(h.Experiments[i]))
		}
		return nil, hostcfg.Experiment{}, fmt.Errorf("%q matches more than one entry; edit host.toml by hand:\n%s", name, strings.Join(have, "\n"))
	}
	want := match[0]

	lines := strings.SplitAfter(string(src), "\n")
	var headers []int
	for i, l := range lines {
		if strings.TrimSpace(l) == header {
			headers = append(headers, i)
		}
	}
	if len(headers) != len(h.Experiments) {
		return nil, hostcfg.Experiment{}, fmt.Errorf("host.toml writes some [[experiment]] entries in a form launch can't edit safely; edit it by hand")
	}
	start := headers[want]
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "[") {
			end = i
			break
		}
	}
	// Blank and comment lines at the end of the block belong to whatever
	// follows; comments directly above the header belong to the entry.
	for end > start+1 && isBlankOrComment(lines[end-1]) {
		end--
	}
	for start > 0 && strings.HasPrefix(strings.TrimSpace(lines[start-1]), "#") {
		start--
	}
	// Don't leave two blank lines where the entry was.
	for start > 0 && strings.TrimSpace(lines[start-1]) == "" && (end == len(lines) || strings.TrimSpace(lines[end]) == "") {
		start--
	}
	out := []byte(strings.Join(append(lines[:start:start], lines[end:]...), ""))
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	after, err := hostcfg.Parse(out)
	if err != nil || len(after.Experiments) != len(h.Experiments)-1 {
		return nil, hostcfg.Experiment{}, fmt.Errorf("internal error: removing the entry left host.toml invalid (%v); edit it by hand", err)
	}
	return out, h.Experiments[want], nil
}

func isBlankOrComment(l string) bool {
	t := strings.TrimSpace(l)
	return t == "" || strings.HasPrefix(t, "#")
}

// Source is how an entry is named in messages: repo//path@branch.
func Source(x hostcfg.Experiment) string {
	s := x.Repo
	if x.Path != "" {
		s += "//" + x.Path
	}
	if x.Branch != "" {
		s += "@" + x.Branch
	}
	return s
}
