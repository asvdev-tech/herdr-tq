package cli

import (
	"fmt"
	"slices"
	"strings"

	"go.asvdev.tech/herdr-tq/internal/app"
	"go.asvdev.tech/herdr-tq/internal/i18n"
	"go.asvdev.tech/herdr-tq/internal/model"
)

func (r *runner) task(v app.TaskView, err error) error {
	if err != nil {
		return err
	}
	if r.json {
		r.print(v)
		return nil
	}
	r.show(v)
	return nil
}

func (r *runner) created(res app.Created) error {
	if r.json {
		r.print(res)
		return nil
	}
	if res.Created {
		fmt.Fprintln(r.out, i18n.T("%s created: %s", res.Task.Key, res.Task.Title))
	} else {
		fmt.Fprintln(r.out, i18n.T("%s already exists: %s", res.Task.Key, res.Task.Title))
	}
	return nil
}

func (r *runner) subCreated(res app.SubCreated) error {
	if r.json {
		r.print(res)
		return nil
	}
	if res.Created {
		fmt.Fprintln(r.out, i18n.T("%s/%s created", res.Task.Key, res.Suffix))
	} else {
		fmt.Fprintln(r.out, i18n.T("%s/%s already exists", res.Task.Key, res.Suffix))
	}
	return nil
}

func tags(l model.Labels, v app.TaskView) string {
	var t []string
	for _, l := range []struct {
		key string
		on  bool
	}{{"needs_me", l.NeedsMe}, {"closable", l.Closable}, {"stale", l.Stale}} {
		if l.on {
			t = append(t, model.LabelTitle(l.key))
		}
	}
	if l.Paused && v.PausedUntil != nil {
		t = append(t, i18n.T("paused until %s", v.PausedUntil.Local().Format("02.01")))
	}
	if len(t) == 0 {
		return ""
	}
	return "[" + strings.Join(t, ", ") + "]"
}

func (r *runner) list(tasks []app.TaskView) {
	if len(tasks) == 0 {
		fmt.Fprintln(r.out, i18n.T("no tasks: tq new <title> or tq import KEY"))
		return
	}
	order := map[model.TaskStatus]int{model.TaskInProgress: 0, model.TaskBacklog: 1, model.TaskDone: 2}
	slices.SortStableFunc(tasks, func(x, y app.TaskView) int { return order[x.Status] - order[y.Status] })
	for _, v := range tasks {
		progress := ""
		if v.Labels.Total > 0 {
			progress = fmt.Sprintf("%d/%d", v.Labels.Done, v.Labels.Total)
		}
		fmt.Fprintf(r.out, "%-12s %-11s %-5s %s %s\n", v.Key, v.Status.Title(), progress, v.Title, tags(v.Labels, v))
		if len(v.Labels.Remaining) > 0 && v.Status != model.TaskDone {
			fmt.Fprintf(r.out, "%-12s %s\n", "", i18n.T("remaining: %s", strings.Join(v.Labels.Remaining, "; ")))
		}
	}
}

func (r *runner) show(v app.TaskView) {
	head := v.Key
	if v.Ticket != "" {
		head += " (" + v.LocalKey + ")"
	}
	fmt.Fprintf(r.out, "%s  %s\n%s %s\n", head, v.Title, i18n.T("%s, profile %s", v.Status.Title(), v.Profile), tags(v.Labels, v))
	if v.PauseReason != "" {
		fmt.Fprintln(r.out, i18n.T("pause: %s", v.PauseReason))
	}
	if p := v.Pipeline; p != nil {
		until := p.Until
		if until == "" {
			until = i18n.T("the end of their routes")
		}
		limit := ""
		if p.MaxAgents > 0 {
			limit = i18n.T(", at most %d of the task", p.MaxAgents)
		}
		if p.CloseDone {
			limit += i18n.T(", closes subtasks at Done")
		}
		fmt.Fprintln(r.out, i18n.T("pipeline: until %s, agents running: %d%s", until, p.Running, limit))
	}
	if len(v.Subtasks) > 0 {
		fmt.Fprintln(r.out, "\n"+i18n.T("subtasks:"))
		for _, s := range v.Subtasks {
			state := s.Stage
			if s.Status == model.SubCancelled {
				state = i18n.T("cancelled")
			}
			var deps []string
			if s.Final {
				deps = append(deps, i18n.T("final"))
			}
			for _, d := range s.Deps {
				mark := i18n.T("waiting")
				if d.Satisfied {
					mark = i18n.T("ready")
				}
				deps = append(deps, i18n.T("after %s until %s: %s", d.On, d.Until, mark))
			}
			line := fmt.Sprintf("  %-10s %-12s %-8s %s", s.Suffix, state, s.Route, s.Title)
			if len(deps) > 0 {
				line += "  (" + strings.Join(deps, "; ") + ")"
			}
			fmt.Fprintln(r.out, line)
		}
	}
	if len(v.Checklist) > 0 {
		fmt.Fprintln(r.out, "\n"+i18n.T("checklist:"))
		for _, c := range v.Checklist {
			mark := "[ ]"
			switch {
			case c.PromotedTo != "":
				mark = "[→" + c.PromotedTo + "]"
			case c.Done:
				mark = "[x]"
			}
			fmt.Fprintf(r.out, "  %d %s %s\n", c.N, mark, c.Text)
		}
	}
	if v.Status != model.TaskDone {
		if len(v.Labels.Remaining) > 0 {
			fmt.Fprintln(r.out, "\n"+i18n.T("remaining before closing: %s", strings.Join(v.Labels.Remaining, "; ")))
		} else if v.Labels.Closable {
			fmt.Fprintln(r.out, "\n"+i18n.T("can be closed: tq close %s", v.Key))
		}
	}
}

func (r *runner) pipelineCheck(c app.PipelineCheck) {
	for _, e := range c.Errors {
		fmt.Fprintln(r.out, i18n.T("error: %s", e))
	}
	for _, w := range c.Warnings {
		fmt.Fprintln(r.out, i18n.T("will wait: %s", w))
	}
	if len(c.Errors) == 0 && len(c.Warnings) == 0 {
		fmt.Fprintln(r.out, i18n.T("nothing stops the pipeline"))
	}
}
