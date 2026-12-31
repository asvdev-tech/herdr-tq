# Dev

1. Gather context and describe the plan to me in plain words: what we change, how we will verify it (locally, on
   a test environment, by hand, not needed). Wait for "ok" — unless the brief says the task runs in a pipeline:
   then go on, and ask only about what is disputable.

   Existing code is not a given: it has bugs, poor algorithms and poor architecture. If the task is better
   solved by reworking what exists (up to the architecture), propose exactly that instead of working around
   the problem with a hack next to it. The condition is an argument in the plan: what is bad now and what gets better.
2. If the repository follows a spec-driven approach (`openspec/` and the like), write the spec from the agreed plan.
3. Code and tests, commit and push the branch; report once you have confirmed the push went through. Do not open
   a PR — that is a separate stage.
4. `tq report success "what was done"`.
