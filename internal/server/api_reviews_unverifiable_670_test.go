package server

import (
	"net/http"
	"reflect"
	"testing"
)

// A PASS review whose channel declared gaps the review sandbox cannot verify
// keeps its verdict and shows the gaps as console warnings (#670).
func TestReviewDetailShowsUnverifiableGapWarningsOfAPassingReview(t *testing.T) {
	const gap = "需要真实上游环境才能确认重试行为"
	fake := newFakeReviewStore()
	env := newM6Env(t, m6Options{store: fake})
	seedSynthesisWorkflow(env, "wf-670-pass", "PASS", map[string]any{
		"summary":  "未发现问题。",
		"warnings": []string{"rv.std.p1: 评审沙箱无法验证：" + gap, "rv.int.p1: 评审沙箱无法验证：" + gap},
	}, "rv.std.p1", "rv.int.p1")
	response := env.businessClient().request(http.MethodGet, "/api/v1/reviews/wf-670-pass", nil, nil)
	assertStatus(t, response, http.StatusOK)
	body := env.decode(t, response)

	if body["verdict"] != "PASS" {
		t.Fatalf("verdict = %v, want PASS", body["verdict"])
	}
	if _, present := body["unresolved"]; present {
		t.Fatalf("a PASS review carries unresolved = %v", body["unresolved"])
	}
	if got := stringList(t, body["warnings"]); len(got) != 2 {
		t.Fatalf("warnings = %q", got)
	}
	want := []string{"评审沙箱无法验证：" + gap + "（rv.std.p1 · rv.int.p1）"}
	if got := stringList(t, body["warnings_text"]); !reflect.DeepEqual(got, want) {
		t.Fatalf("warnings_text:\n got %q\nwant %q", got, want)
	}
}
