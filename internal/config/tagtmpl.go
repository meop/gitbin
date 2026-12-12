package config

import (
	"fmt"
	"strings"
)

// VersionPlaceholder stands for the version in a tag template.
const VersionPlaceholder = "{version}"

// DefaultTag is the tag template of a package with no registry `tag`.
const DefaultTag TagTemplate = "v" + VersionPlaceholder

// BareTag is the default's second form, tried after DefaultTag.
const BareTag TagTemplate = VersionPlaceholder

// TagTemplate is the literal text around one {version} in a project's release tags. The empty template is DefaultTag.
type TagTemplate string

// ParseTagTemplate is s as a template. It must hold {version} exactly once.
func ParseTagTemplate(s string) (TagTemplate, error) {
	if n := strings.Count(s, VersionPlaceholder); n != 1 {
		return "", fmt.Errorf("tag %q must contain %s exactly once, has %d", s, VersionPlaceholder, n)
	}
	return TagTemplate(s), nil
}

func (t TagTemplate) text() string {
	if t == "" {
		return string(DefaultTag)
	}
	return string(t)
}

// String is the template as written, the default's when there is none.
func (t TagTemplate) String() string { return t.text() }

// Prefix is the literal text before {version}.
func (t TagTemplate) Prefix() string {
	pre, _, _ := strings.Cut(t.text(), VersionPlaceholder)
	return pre
}

func (t TagTemplate) suffix() string {
	_, suf, _ := strings.Cut(t.text(), VersionPlaceholder)
	return suf
}

// Format is the tag of version, with its leading junk stripped.
func (t TagTemplate) Format(version string) string {
	return t.Prefix() + NormalizeVersion(version) + t.suffix()
}

// Parse is the version in tag, and whether tag fits the template; the version starts at its first digit. A pre-release
// version parses.
func (t TagTemplate) Parse(tag string) (string, bool) {
	rest, ok := strings.CutPrefix(tag, t.Prefix())
	if !ok {
		return "", false
	}
	ver, ok := strings.CutSuffix(rest, t.suffix())
	if !ok || ver == "" || ver[0] < '0' || ver[0] > '9' {
		return "", false
	}
	if _, err := ParseConstraint(ver); err != nil {
		return "", false
	}
	return ver, true
}

// Spec is how the registry says a package's releases are named and laid out. The zero Spec is the default.
type Spec struct {
	Tag TagTemplate
	// Pointer is the name of an asset whose content is the tag holding the binaries; empty for a release holding its own.
	Pointer string
}

// Forms are the spec as one spec per tag form, in the order tried: a registry `tag` is one form, the default is
// "v{version}" then "{version}".
func (s Spec) Forms() []Spec {
	if s.Tag != "" {
		return []Spec{s}
	}
	return []Spec{{Tag: DefaultTag, Pointer: s.Pointer}, {Tag: BareTag, Pointer: s.Pointer}}
}

// Match is the version in tag, which form it fits (an index into Forms), and whether it fits one. The forms are
// disjoint.
func (s Spec) Match(tag string) (ver string, form int, ok bool) {
	for i, f := range s.Forms() {
		if ver, ok := f.Tag.Parse(tag); ok {
			return ver, i, true
		}
	}
	return "", 0, false
}

// Describe is the spec's templates as an error names them.
func (s Spec) Describe() string {
	forms := s.Forms()
	names := make([]string, len(forms))
	for i, f := range forms {
		names[i] = fmt.Sprintf("%q", f.Tag.String())
	}
	return strings.Join(names, " or ")
}
