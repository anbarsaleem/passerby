package reaper

import (
	"maps"
	"slices"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

const maxErrorText = 500

// problem is something to log when it starts and when it ends, not on every pass.
type problem struct {
	text string
	user *User
	err  error
}

func (p problem) attrs() []any {
	var list []any
	if p.user != nil {
		list = append(list, "user", p.user.Name, "id", p.user.ID)
	}
	if p.err != nil {
		list = append(list, "error", core.SanitizeTextLimit(p.err.Error(), maxErrorText))
	}
	return list
}

// report logs the problems that are new. If the pass was complete, it also logs
// those that are over.
func (r *Reaper) report(current map[string]problem, complete bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, key := range slices.Sorted(maps.Keys(current)) {
		if _, known := r.open[key]; !known {
			r.open[key] = current[key]
			r.log.Warn(current[key].text, current[key].attrs()...)
		}
	}
	if !complete {
		return
	}
	for _, key := range slices.Sorted(maps.Keys(r.open)) {
		if _, still := current[key]; !still {
			p := r.open[key]
			p.err = nil
			r.log.Info("over: "+p.text, p.attrs()...)
			delete(r.open, key)
		}
	}
}

func (r *Reaper) reportResult(res Result, complete bool) {
	current := map[string]problem{}
	for _, u := range res.Malformed {
		current["malformed "+u.ID] = problem{text: "user has a malformed marker or an unreadable policy and is left alone", user: &u}
	}
	for _, f := range res.Failed {
		current["failed "+f.ID] = problem{text: "cannot finish with expired user, will keep trying", user: &f.User, err: f.Err}
	}
	for _, s := range res.Skipped {
		if s.Reason == errAdmin.Error() {
			current["admin "+s.ID] = problem{text: "administrator has an expired marker and is left alone", user: &s.User}
		}
	}
	if r.opts.DryRun {
		for _, u := range slices.Concat(res.Removed, res.Disabled) {
			current["dry run "+u.ID] = problem{text: "dry run: expired user would lose access", user: &u}
		}
	}
	r.report(current, complete)
}

func attrs(u core.User) []any {
	p := printable(u)
	return []any{"user", p.Name, "id", p.ID}
}
