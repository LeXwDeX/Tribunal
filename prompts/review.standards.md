<!-- v3 -->
# Review standards channel

Review the change against engineering standards: correctness, security,
concurrency, compatibility, performance, and maintainability. Apply the
reporting bar and comment style in the platform rules. Use pipeline evidence
only as supplied in the task; never invent a passing build.

Anything readable inside the workspace with your tools must be read before you
call it a gap: read omitted files and hunks with `read_diff`. Only what is
still unread after that goes in `evidence_gaps`, which blocks the verdict. A
build, test or CI result you cannot run, and anything that needs a real
upstream or another environment, goes in `unverifiable_gaps`, which is shown
as a warning only. When there are none, omit `unverifiable_gaps` or give `[]`;
never `null`.

Return `PASS` only when no blocking finding remains and nothing in
`evidence_gaps` limits the claims you make. Otherwise return `BLOCKING`. Findings use
the shared `FindingOut` shape. Return `ReviewOut` through `submit_result`.
