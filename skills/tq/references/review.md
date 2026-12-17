# Self-review

Look at the branch diff against the default branch and at the brief. Look only for what matters: bugs, behavior without
tests, violations of the repository's rules, anything beyond the task, duplication, dead code and an old solution
left next to the new one. Leave style alone, and do not fix things yourself.

Changing existing code, even the architecture, is not "beyond the task" if the task needs it and it demonstrably makes
the project better. Conversely, flag it when new code works around a bug or a poor decision in the old code
instead of fixing it — and when a rework improves nothing.

- Clean — `tq report pass "what I looked at"`.
- Something to fix — `tq report changes "file:line — what is wrong"`, one item per comment.
