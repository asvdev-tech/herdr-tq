# Failed CI

The message lists the failed builds and a summary: the step and the log lines before the error. If that is not enough,
open the build log via the link.

- The cause is in the PR's code — reproduce locally, fix, run the same checks and push as one commit.
  `tq report success "what was fixed"`.
- A flake, infrastructure, or someone else's breakage — push nothing: tell me here what failed and why, with a link to the log.

Do not merge the PR, do not restart the build.
