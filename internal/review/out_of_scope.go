package review

import (
	"fmt"
	"strings"
)

// maxOutOfScopeFindingWarnings bounds how many dropped out-of-scope P0/P1
// findings are named in the review warnings; the rest are counted.
const maxOutOfScopeFindingWarnings = 5

const (
	maxOutOfScopePath   = 120
	maxOutOfScopeTitle  = 100
	maxOutOfScopeReason = 100
)

// outOfScopeSevere collects the P0/P1 findings an incremental review dropped
// because they sit outside the rechecked file set. The drop and the evidence
// gap signal stay as they are; this only keeps enough of each finding to tell
// the reader what was dropped. A finding that several channels report counts
// once.
type outOfScopeSevere struct {
	items []FindingOut
	seen  map[string]struct{}
}

func (c *outOfScopeSevere) add(finding FindingOut) {
	key := fmt.Sprintf("%s\x00%s\x00%d\x00%s", finding.Severity, finding.Path, finding.Line, finding.Title)
	if _, ok := c.seen[key]; ok {
		return
	}
	if c.seen == nil {
		c.seen = make(map[string]struct{})
	}
	c.seen[key] = struct{}{}
	c.items = append(c.items, finding)
}

// warnings renders the review notes: one line per listed finding and, past the
// limit, one line that counts the rest. Titles and bodies are model text, so
// each part is flattened to one line and clipped; the publisher escapes it.
func (c *outOfScopeSevere) warnings() []string {
	out := make([]string, 0, maxOutOfScopeFindingWarnings+1)
	for i, finding := range c.items {
		if i == maxOutOfScopeFindingWarnings {
			out = append(out, fmt.Sprintf("另有 %d 项增量评审范围外的 P0/P1 发现未逐条列出，同样未发布，结论不覆盖。", len(c.items)-i))
			break
		}
		location := oneLine(finding.Path, maxOutOfScopePath)
		if finding.Line > 0 {
			location = fmt.Sprintf("%s:%d", location, finding.Line)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "增量评审范围外的 %s 发现（未发布，该文件未被本次评审复核，结论不覆盖）：%s %s",
			finding.Severity, location, oneLine(finding.Title, maxOutOfScopeTitle))
		if reason := oneLine(finding.Body, maxOutOfScopeReason); reason != "" {
			b.WriteString("；理由：")
			b.WriteString(reason)
		}
		out = append(out, b.String())
	}
	return out
}
