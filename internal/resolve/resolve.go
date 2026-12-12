// Package resolve turns what a user typed into sources.
//
// A bare name is the registry's alone and is never looked up remotely. A slashed name is host/path when its first
// component is a host, else org/project, which the registry answers first and every known host after, by exact path.
// Nothing is searched or guessed: where several hosts have the project, the user chooses.
package resolve

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/meop/gitbin/internal/config"
	"github.com/meop/gitbin/internal/parallel"
	"github.com/meop/gitbin/internal/provider"
)

type Status int

const (
	// Found: the project is there, with a release the request matches.
	Found Status = iota
	// Absent: the host answered that it is not.
	Absent
	// Failed: the host did not answer, so whether the project is there is not known.
	Failed
)

func (s Status) String() string {
	return [...]string{"found", "absent", "failed"}[s]
}

type HostResult struct {
	Host    string
	Source  string
	Status  Status
	Err     error
	Release provider.Release
}

type Match struct {
	// Name is the registry's key for the source, else the project's last path component.
	Name   string
	Source string
	Host   string
	// Release is set when a host lookup found it; a registry match leaves it unset.
	Release *provider.Release
}

// Outcome is what a name resolved to, matches in host order.
type Outcome struct {
	Matches []Match
	Failed  []HostResult
	// Results is empty when the registry or a full path answered.
	Results []HostResult
	// Note explains a non-obvious no match: a dotted first component no provider answered at.
	Note string

	order []string
}

// FailedAhead are the failed hosts before m's in host order: a pick of the first row took it blind.
func (o Outcome) FailedAhead(m Match) []HostResult {
	at := slices.Index(o.order, m.Host)
	var ahead []HostResult
	for _, f := range o.Failed {
		if i := slices.Index(o.order, f.Host); i >= 0 && (at < 0 || i < at) {
			ahead = append(ahead, f)
		}
	}
	return ahead
}

type Resolver struct {
	Router   *provider.Router
	Manifest *config.Manifest
	Registry config.Registry
	Workers  int
}

// Resolve is the sources typed names for ver ("" for the latest). A name that resolves to nothing is an Outcome with no
// matches; an error needs no more explanation.
func (r *Resolver) Resolve(ctx context.Context, typed, ver string) (Outcome, error) {
	return r.resolve(ctx, typed, ver, false)
}

// Find is Resolve for a reading command: a slashed name with no registry match is also looked up on the host named.
func (r *Resolver) Find(ctx context.Context, typed string) (Outcome, error) {
	return r.resolve(ctx, typed, "", true)
}

func (r *Resolver) resolve(ctx context.Context, typed, ver string, find bool) (Outcome, error) {
	if !strings.Contains(typed, "/") {
		return r.bare(typed)
	}
	first, rest, _ := strings.Cut(typed, "/")
	if strings.Contains(first, ":") {
		return Outcome{}, provider.ValidHost(first)
	}
	out := Outcome{order: r.Router.Hosts.Order()}
	if err := r.Router.Hosts.Conflict(first); err != nil {
		return Outcome{}, err
	}
	if _, ok := r.Router.Hosts.Known(first); ok {
		return r.fullPath(ctx, out, typed, ver, find)
	}
	if strings.Contains(first, ".") {
		if _, err := r.Router.Hosts.Provider(ctx, first, rest); err == nil {
			return r.fullPath(ctx, out, typed, ver, find)
		} else if errors.Is(err, provider.ErrNoProvider) {
			out.Note = fmt.Sprintf("probing %s found no supported provider at that address", first)
		} else {
			out.Note = fmt.Sprintf("probing %s failed: %v", first, err)
		}
	}
	return r.project(ctx, out, typed, ver)
}

// A bare name is the registry's, the manifest's or the built-ins', and nobody else's.
func (r *Resolver) bare(name string) (Outcome, error) {
	if err := config.ValidateName(name); err != nil {
		return Outcome{}, err
	}
	name = config.CanonicalName(name, r.Manifest, r.Registry)
	sources := config.LookupSources(name, r.Manifest, r.Registry)
	if len(sources) == 0 {
		return Outcome{}, fmt.Errorf("not in the registry: %q (name it as org/project or host/org/project to look on the hosts)", name)
	}
	out := Outcome{order: r.Router.Hosts.Order()}
	var ms []Match
	for _, src := range sources {
		ms = append(ms, Match{Name: name, Source: src, Host: hostOf(src)})
	}
	ms, err := r.usable(ms, out.order)
	if err != nil {
		return Outcome{}, err
	}
	out.Matches = ms
	return out, nil
}

// usable drops matches on hosts the registry's files disagree on; when none is left the first conflict is the error.
func (r *Resolver) usable(ms []Match, order []string) ([]Match, error) {
	rank := func(host string) int {
		if i := slices.Index(order, host); i >= 0 {
			return i
		}
		return len(order)
	}
	var kept []Match
	var conflict error
	for _, m := range ms {
		if err := r.Router.Hosts.Conflict(m.Host); err != nil {
			if conflict == nil {
				conflict = err
			}
			continue
		}
		kept = append(kept, m)
	}
	if len(kept) == 0 && conflict != nil {
		return nil, conflict
	}
	sort.SliceStable(kept, func(i, j int) bool { return rank(kept[i].Host) < rank(kept[j].Host) })
	return kept, nil
}

func (r *Resolver) fullPath(ctx context.Context, out Outcome, source, ver string, find bool) (Outcome, error) {
	host, p, err := provider.SplitSource(source)
	if err != nil {
		return Outcome{}, fmt.Errorf("invalid source %q: want host/org/project", source)
	}
	if err := provider.ValidHost(host); err != nil {
		return Outcome{}, err
	}
	if key, ok := r.registryKeyFor(source); ok {
		out.Matches = []Match{{Name: key, Source: source, Host: host}}
		return out, nil
	}
	m := Match{Name: path.Base(p), Source: source, Host: host}
	if !find {
		out.Matches = []Match{m}
		return out, nil
	}
	res := r.lookup(ctx, host, p, ver)
	out.Results = []HostResult{res}
	return out.add(res, m.Name), nil
}

func (r *Resolver) project(ctx context.Context, out Outcome, p, ver string) (Outcome, error) {
	if _, _, err := provider.SplitSource("x/" + p); err != nil {
		return Outcome{}, fmt.Errorf("invalid name %q: want org/project or host/org/project", p)
	}
	if ms := r.registryMatches(p); len(ms) > 0 {
		ms, err := r.usable(ms, out.order)
		if err != nil {
			return Outcome{}, err
		}
		out.Matches = ms
		return out, nil
	}
	hosts := out.order
	tasks := make([]parallel.Task[HostResult], len(hosts))
	for i, host := range hosts {
		tasks[i] = parallel.Task[HostResult]{
			Name: host,
			Run:  func() (HostResult, error) { return r.lookup(ctx, host, p, ver), nil },
		}
	}
	for _, res := range parallel.Run(ctx, tasks, r.Workers) {
		out.Results = append(out.Results, res.Value)
		out = out.add(res.Value, path.Base(p))
	}
	return out, nil
}

func (o Outcome) add(res HostResult, name string) Outcome {
	switch res.Status {
	case Found:
		rel := res.Release
		o.Matches = append(o.Matches, Match{Name: name, Source: res.Source, Host: res.Host, Release: &rel})
	case Failed:
		o.Failed = append(o.Failed, res)
	}
	return o
}

func (r *Resolver) lookup(ctx context.Context, host, p, ver string) HostResult {
	res := HostResult{Host: host, Source: host + "/" + p}
	name, err := r.Router.Hosts.Provider(ctx, host, p)
	if err != nil {
		res.Status, res.Err = Failed, err
		return res
	}
	// GitHub's projects are owner/repo, so a longer path needs no request
	if name == provider.GitHub && strings.Count(p, "/") != 1 {
		res.Status = Absent
		return res
	}
	rel, err := provider.ReleaseFor(ctx, r.Router, res.Source, ver, r.Registry.SpecFor("", res.Source))
	switch {
	case err == nil:
		res.Status, res.Release = Found, rel
	case provider.Absent(err):
		res.Status, res.Err = Absent, err
	default:
		res.Status, res.Err = Failed, err
	}
	return res
}

// Where two keys have source, the first sorted wins.
func (r *Resolver) registryKeyFor(source string) (string, bool) {
	for _, k := range r.Registry.Names() {
		for _, e := range r.Registry.Pkgs[k] {
			if e.Source == source {
				return k, true
			}
		}
	}
	return "", false
}

func (r *Resolver) registryMatches(p string) []Match {
	var ms []Match
	for _, k := range r.Registry.Names() {
		for _, e := range r.Registry.Pkgs[k] {
			host, sp, err := provider.SplitSource(e.Source)
			if err != nil || sp != p {
				continue
			}
			ms = append(ms, Match{Name: k, Source: e.Source, Host: host})
		}
	}
	return ms
}

func hostOf(source string) string {
	h, _, _ := strings.Cut(source, "/")
	return h
}
