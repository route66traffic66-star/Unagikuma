package importer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/githubflyideas/unagikuma/internal/config"
	"github.com/githubflyideas/unagikuma/internal/tunables"
)

// One record that monitors.conf cannot hold must not cost the others: what
// is only out of bounds is brought to the nearest bound, and what cannot be
// written at all is left out with its reason, before anything is stored.

// fit brings what the other tool allows and this one does not within
// bounds, and says so in the report.
func (r *Result) fit() {
	gone := map[string]string{}
	for i := range r.sections {
		for j := range r.sections[i].recs {
			rec := &r.sections[i].recs[j]
			it := r.itemOf(rec)
			if config.IsMonitorType(rec.Type) {
				fitTimes(rec, it)
			}
			if key := joinLines(rec, it); key != "" {
				gone[rec.Name] = "Its " + key + " has a line break, which a line of monitors.conf cannot hold."
			}
		}
	}
	r.leaveOut(gone)
}

// fitTimes brings a monitor's timing within what a check may have.
func fitTimes(rec *config.RecordSpec, it *Item) {
	near := func(what, v string) string {
		d, err := tunables.ParseDuration(v)
		if err != nil {
			return v
		}
		to := config.NearestTime(what, d)
		if to == d {
			return v
		}
		bound := "the longest"
		if to > d {
			bound = "the shortest"
		}
		s := shortDur(to)
		it.attention(fmt.Sprintf("Its %s is %s there; %s here is %s, so it was set to that.", what, shortDur(d), bound, s), "")
		return s
	}
	if rec.Interval != "" {
		rec.Interval = near("interval", rec.Interval)
	}
	for i := range rec.Opts {
		o := &rec.Opts[i]
		switch o.Key {
		case "retry", "timeout":
			o.Value = near(o.Key, o.Value)
		case "attempts":
			if n, err := strconv.Atoi(o.Value); err == nil && n > config.MaxAttempts {
				it.attention(fmt.Sprintf("It is a problem after %d failed checks there; the most here is %d, so it was set to that.", n, config.MaxAttempts), "")
				o.Value = strconv.Itoa(config.MaxAttempts)
			}
		}
	}
}

func shortDur(d time.Duration) string {
	if d%time.Second == 0 {
		return humanDur(int(d / time.Second))
	}
	return d.String()
}

// joinLines puts values of several lines on one, where that means the same
// or can be said. It names the option that cannot be written.
func joinLines(rec *config.RecordSpec, it *Item) string {
	for i := range rec.Opts {
		o := &rec.Opts[i]
		if !strings.ContainsAny(o.Value, "\r\n") {
			continue
		}
		switch {
		case o.Key == "body":
			var b bytes.Buffer
			if json.Compact(&b, []byte(o.Value)) == nil {
				o.Value = b.String() // the same document
				continue
			}
			o.Value = strings.Join(strings.FieldsFunc(o.Value, isBreak), " ")
			it.attention("Its request body has several lines; they are sent as one line, with a space for each line break.", "Test it, if the service minds the line breaks.")
		case o.Key == "keyword", o.Key == "absent":
			lines := strings.FieldsFunc(o.Value, isBreak)
			lines = slices.DeleteFunc(lines, func(s string) bool { return strings.TrimSpace(s) == "" })
			if len(lines) == 0 {
				return o.Key
			}
			o.Value = strings.TrimSpace(lines[0])
			it.attention("Its keyword has several lines; only the first one is looked for.", "Check that the first line is enough to tell the page by.")
		case strings.HasPrefix(o.Key, "header."):
			o.Value = strings.Join(strings.FieldsFunc(o.Value, isBreak), " ")
			it.attention("The value of its header "+strings.TrimPrefix(o.Key, "header.")+" has several lines; they were joined.", "")
		default:
			return o.Key
		}
	}
	if strings.ContainsAny(rec.Target, "\r\n") {
		return "address"
	}
	return ""
}

func isBreak(r rune) bool { return r == '\n' || r == '\r' }

// itemOf is the report's line for a record (a spare one when there is
// none, so that a remark needs no test).
func (r *Result) itemOf(rec *config.RecordSpec) *Item {
	for i := range r.Items {
		if it := &r.Items[i]; it.Name == rec.Name && it.carried() && config.IsMonitorType(rec.Type) == (it.Kind == "monitor") {
			return it
		}
	}
	return &Item{}
}

// carried reports an item that has a record in the import.
func (it *Item) carried() bool { return it.Status == StatusImported || it.Status == StatusAttention }

// leaveOutInvalid leaves out the records the target configuration refuses,
// until it takes the rest. It returns what is wrong apart from them.
func (r *Result) leaveOutInvalid(check func(*Result) map[string]string) string {
	if check == nil {
		return ""
	}
	for {
		n := 0
		for _, s := range r.sections {
			n += len(s.recs)
		}
		if n == 0 {
			return ""
		}
		wrong := check(r)
		for name, msg := range wrong {
			if name != "" {
				wrong[name] = "monitors.conf cannot hold it: " + strings.TrimSuffix(msg, ".") + "."
			}
		}
		other := wrong[""]
		delete(wrong, "")
		if r.leaveOut(wrong) == 0 {
			for _, msg := range wrong {
				other = msg // of a record that is not one of the import's
			}
			return other
		}
	}
}

// leaveOut takes records out of the import, each with its reason, and what
// refers to them with it. It returns how many it took out.
func (r *Result) leaveOut(why map[string]string) int {
	n := 0
	for name, reason := range why {
		for i := range r.Items {
			it := &r.Items[i]
			if it.Name == name && it.carried() {
				it.Status, it.Why, it.Todo = StatusLeftOut, reason, "Add it by hand, or change it there and import it again."
			}
		}
	}
	gone := map[string]bool{}
	for name := range why {
		gone[name] = true
	}
	n = r.takeOut(gone, func(config.RecordSpec) bool { return true })
	for i := range r.sections {
		for j := range r.sections[i].recs {
			r.forget(&r.sections[i].recs[j], gone)
		}
	}
	return n
}

// takeOut removes the named records with their secrets and push URLs.
func (r *Result) takeOut(names map[string]bool, which func(config.RecordSpec) bool) int {
	n := 0
	for si := range r.sections {
		recs := r.sections[si].recs[:0]
		for _, rec := range r.sections[si].recs {
			if !names[rec.Name] || !which(rec) {
				recs = append(recs, rec)
				continue
			}
			n++
			for _, o := range rec.Opts {
				for _, sn := range secretRefs(o.Value) {
					delete(r.Secrets, sn)
				}
			}
			switch {
			case config.IsMonitorType(rec.Type):
				r.Monitors--
				delete(r.PushTokens, rec.Name)
			case rec.Type == "CHANNEL":
				r.Channels--
			}
		}
		r.sections[si].recs = recs
	}
	return n
}

// forget takes names that were left out from the lists of a record that
// stays: a monitor without its policy uses the default one, a channel that
// is gone leaves its policy the others.
func (r *Result) forget(rec *config.RecordSpec, gone map[string]bool) {
	var lost []string
	opts := rec.Opts[:0]
	for _, o := range rec.Opts {
		prefix, list := "", o.Value
		switch o.Key {
		case "parent", "policy", "chain", "members":
		case "period":
			if rec.Type != "CHANNEL" {
				list = ""
			}
		case "select":
			if prefix, list = "name:", strings.TrimPrefix(o.Value, "name:"); list == o.Value {
				list = ""
			}
		default:
			list = ""
		}
		if list != "" {
			names := strings.Split(list, ",")
			kept := slices.DeleteFunc(slices.Clone(names), func(s string) bool { return gone[strings.TrimSpace(s)] })
			if len(kept) < len(names) {
				lost = append(lost, o.Key)
				if len(kept) == 0 {
					continue
				}
				o.Value = prefix + strings.Join(kept, ",")
			}
		}
		opts = append(opts, o)
	}
	rec.Opts = opts
	if len(lost) > 0 {
		r.itemOf(rec).attention("Something it names in "+strings.Join(lost, ", ")+" was not imported and was taken out.", "See the list of what was not imported.")
	}
}
