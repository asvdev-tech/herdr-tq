# Before a pipeline run

`tq pipeline <task>` starts subtask agents by itself, each as soon as its dependencies allow, and does not wait
for the person in between. Whatever is left undecided stops an agent midway until the person answers. Find it
before the start, together with the person.

1. **Mechanical check** — `tq pipeline <task> --check`, with the `--until` and `--max` the person wants.
   Errors stop the start:
   - no repository — ask where the clone is: `tq sub update <task>/<suffix> --repo <clone>`;
   - Claude does not trust a repository — name it and ask whether it may be trusted; only after a yes:
     `tq sub update <task>/<suffix> --trust`;
   - no post-release check — ask which one: `--check-template <name>` (templates are in `[checks]`).

   Warnings are stages where the pipeline will wait for the person (review, accepting a result): name them.
2. **By meaning** — read `tq show <task> --json`, the ticket and each subtask's note. Look for what an agent
   cannot decide alone:
   - a fork without a decision: two ways to do it, an open question in a note or the ticket;
   - unclear scope, or no way to tell the subtask is done;
   - subtasks that touch the same code or need each other's result but have no `--after` between them;
   - work the task needs that no subtask covers.
3. **Each finding goes to the person** with options. Decided — record it in the subtask note
   (`tq sub update <task>/<suffix> --note "…"`): the note goes into the agent's brief. Left open on purpose —
   tell the person which subtask will ask and when.
4. **Summing up**: if the result should be checked as a whole and there is no final subtask, offer one:
   `tq sub add <task> summary "Sum up" --route summary --final`. Without it the task session gets the summary.
5. **The plan** — what starts first, what goes in parallel, until which stage (`--until`), the task's limit
   (`--max`; the board's one is `[pipeline] max_agents`), whether Done subtasks get closed (`--close`). After
   the person's ok — `tq pipeline <task> …` and show what started.

Do not start the pipeline and do not trust a repository without the person's yes. Stop it with
`tq pipeline <task> --stop`: running agents finish, new ones do not start.
