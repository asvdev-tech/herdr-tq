# Push

Merge the subtask branch into the default branch and push — without a PR.

1. `git fetch origin` and rebase the branch onto `origin/<default>`. On a conflict, do not guess — ask me: `tq ask`.
2. If the rebase brought anything in, run the same checks as in Test on the new head.
3. `git push origin HEAD:<default>`. Rejected (the branch moved ahead, branch protection) — repeat from step 1 or ask me.
4. `tq report success "what was pushed"`. tq takes the worktree HEAD itself and checks that it is on the server; when not reporting from the
   worktree, pass `--commit <sha>`.

Never force-push (`--force`) and never skip hooks.
