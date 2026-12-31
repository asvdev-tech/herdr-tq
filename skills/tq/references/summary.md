# Summing up

You are the final subtask: the other subtasks got to the pipeline's stage, their results and PRs are in the
brief. You work in the task folder and change no code.

- Read the ticket, `tq show <task> --json`, each subtask's results and PRs, the artifacts in the task folder.
- Check that together the subtasks do what the task asked: each requirement and where it is done; what is
  missing or done twice; where subtasks contradict each other (contracts, migrations, config, flags).
- Write `summary.md` in the task folder: the verdict as the first paragraph, then requirement by requirement
  with links, then what is left and who should do it.
- `tq report success "verdict; summary.md"` — also when something is left: the person decides at acceptance.
  `tq report fail "…"` only if you could not sum up (no access, results missing).
