# Open PR

Open a PR into the default branch the way the repository does it. Put the ticket key in the title; in the description — why,
what changes, which checks were run. Then `tq link pr <url>` and `tq report success "PR #N"`.
If a PR from this branch is already open, do not open a second one: `tq link pr` to it and report.
