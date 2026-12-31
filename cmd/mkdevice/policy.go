package main

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Which properties an application can read is said by the phone's SELinux policy: each
// property has a type, and the policy lets each kind of process read some of them. Phones
// differ, and not only by their Android: the vendor's part keeps the rules of the version
// it was made for.

// application is the type of the process of an application that is for the newest Android.
const application = "untrusted_app"

// hiddenProperties are those of names that an application cannot read, which it sees as
// not there.
func hiddenProperties(src *source, names []string) ([]string, error) {
	p, err := readPolicy(src)
	if err != nil {
		return nil, err
	}
	var hidden []string
	readable := map[string]bool{}
	for _, name := range names {
		t := p.typeOf(name)
		if _, done := readable[t]; !done {
			readable[t] = p.reads(application, t)
		}
		if !readable[t] {
			hidden = append(hidden, name)
		}
	}
	slices.Sort(hidden)
	return hidden, nil
}

// policy is what matters here of the policy's text (CIL): the sets that types are in, the
// rules that let a process read files, and the type of each property.
type policy struct {
	sets  map[string][]expr // by name: what each statement puts in it
	rules []rule
	exact map[string]string // the type of a property
	start map[string]string // of those that begin so
}

type rule struct{ who, what expr }

// expr is a name, or a list of them that may begin with an operator.
type expr struct {
	name string
	list []expr
}

var policyFile = regexp.MustCompile(`(^|/)etc/selinux/(\w+_property_contexts|(plat|system_ext|product|vendor|odm)_sepolicy\.cil|plat_pub_versioned\.cil)$`)

func readPolicy(src *source) (*policy, error) {
	files := src.matching(policyFile.MatchString)
	version := src.first("vendor/etc/selinux/plat_sepolicy_vers.txt", "system/vendor/etc/selinux/plat_sepolicy_vers.txt")
	if len(files) == 0 || version == "" {
		return nil, errors.New("no policy in the system")
	}
	b, err := src.read(version)
	if err != nil {
		return nil, err
	}
	// The names that the vendor's part uses are those of its version, and a file of each
	// other part says what they are now.
	of := strings.TrimSpace(string(b))
	mapping := src.matching(func(p string) bool {
		return strings.HasSuffix(path.Dir(p), "etc/selinux/mapping") && (path.Base(p) == of+".cil" || path.Base(p) == of+".compat.cil")
	})
	if len(mapping) == 0 {
		return nil, fmt.Errorf("the policy does not know version %q, which is the vendor's", of)
	}
	p := &policy{sets: map[string][]expr{}, exact: map[string]string{}, start: map[string]string{}}
	for _, f := range append(files, mapping...) {
		b, err := src.read(f)
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(f, "_contexts") {
			p.contexts(string(b))
			continue
		}
		all, err := parseCIL(string(b))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		p.statements(all)
	}
	if len(p.rules) == 0 || len(p.start)+len(p.exact) == 0 {
		return nil, errors.New("the policy says nothing of properties")
	}
	return p, nil
}

func (p *policy) contexts(text string) {
	for line := range strings.Lines(text) {
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		context := strings.Split(f[1], ":")
		if len(context) < 3 {
			continue
		}
		if len(f) > 2 && f[2] == "exact" {
			p.exact[f[0]] = context[2]
		} else {
			p.start[strings.TrimSuffix(f[0], "*")] = context[2]
		}
	}
}

func (p *policy) typeOf(property string) string {
	if t, ok := p.exact[property]; ok {
		return t
	}
	for n := len(property); n >= 0; n-- {
		if t, ok := p.start[property[:n]]; ok {
			return t
		}
	}
	return "default_prop"
}

func (p *policy) statements(all []expr) {
	for _, s := range all {
		l := s.list
		if len(l) < 3 {
			continue
		}
		switch l[0].name {
		case "optional":
			p.statements(l[2:])
		case "typeattributeset":
			p.sets[l[1].name] = append(p.sets[l[1].name], l[2])
		case "allow":
			if what := l[len(l)-1].list; len(l) == 4 && len(what) == 2 && what[0].name == "file" && slices.ContainsFunc(what[1].list, func(e expr) bool { return e.name == "read" }) {
				p.rules = append(p.rules, rule{l[1], l[2]})
			}
		}
	}
}

// reads reports whether a process of a type may read files of another.
func (p *policy) reads(process, file string) bool {
	who, what := map[string]bool{}, map[string]bool{}
	return slices.ContainsFunc(p.rules, func(r rule) bool { return p.in(file, r.what, what) && p.in(process, r.who, who) })
}

// in reports whether a type is one of those of e. known has the answers for sets.
func (p *policy) in(t string, e expr, known map[string]bool) bool {
	if e.list == nil {
		if e.name == t {
			return true
		}
		yes, done := known[e.name]
		if statements, isSet := p.sets[e.name]; isSet && !done {
			known[e.name] = false // while it is being answered
			yes = slices.ContainsFunc(statements, func(s expr) bool { return p.in(t, s, known) })
			known[e.name] = yes
		}
		return yes
	}
	if len(e.list) == 0 {
		return false
	}
	rest := e.list[1:]
	isIn := func(s expr) bool { return p.in(t, s, known) }
	switch e.list[0].name {
	case "and":
		return !slices.ContainsFunc(rest, func(s expr) bool { return !isIn(s) })
	case "not":
		return !slices.ContainsFunc(rest, isIn)
	case "all":
		return true
	case "or":
		return slices.ContainsFunc(rest, isIn)
	}
	return slices.ContainsFunc(e.list, isIn)
}

// parseCIL reads the lists of a file. A list that is empty has a list, which is empty.
func parseCIL(text string) ([]expr, error) {
	open := [][]expr{nil}
	for i := 0; i < len(text); {
		switch c := text[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == ';':
			n := strings.IndexByte(text[i:], '\n')
			if n < 0 {
				n = len(text) - i
			}
			i += n
		case c == '(':
			open = append(open, []expr{})
			i++
		case c == ')':
			if len(open) == 1 {
				return nil, errors.New("a list ends that did not begin")
			}
			done := open[len(open)-1]
			open = open[:len(open)-1]
			open[len(open)-1] = append(open[len(open)-1], expr{list: done})
			i++
		default:
			n := strings.IndexAny(text[i:], " \t\r\n();")
			if c == '"' {
				if n = strings.IndexByte(text[i+1:], '"'); n >= 0 {
					n += 2
				}
			}
			if n < 0 {
				n = len(text) - i
			}
			open[len(open)-1] = append(open[len(open)-1], expr{name: text[i : i+n]})
			i += n
		}
	}
	if len(open) != 1 {
		return nil, errors.New("a list does not end")
	}
	return open[0], nil
}
