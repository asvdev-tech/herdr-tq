# Observation

First make sure the rollout has landed: the new version is running. tq may only have learned about the release start or
a merged version bump, and the rollout reaches running instances with a delay. If not — check every
5 minutes for up to 20 minutes; if it still hasn't landed, call me: `tq ask "rollout did not land in 20 minutes: what is visible"`.
Then check what is set in "What to check after release" and compare with the period before the actual
rollout. No data — say so. Roll nothing back.
`tq report pass "what I looked at"` or `tq report degraded "what is wrong, since when, links"`.
