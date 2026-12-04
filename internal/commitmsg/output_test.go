package commitmsg

import (
	"errors"
	"strings"
	"testing"
)

func TestCommitDraftOutput(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
		err             error
	}{
		{name: "JSON title", raw: `{"subject":"fix: handle errors"}`, want: "fix: handle errors"},
		{name: "JSON fence", raw: "```json\r\n{\"subject\":\"feat: handle Unicode\"}\r\n```", want: "feat: handle Unicode"},
		{name: "commentary", raw: "Here is the message:\n```json\n{\"subject\":\"fix: sync refs\"}\n```\nHope this helps!", want: "fix: sync refs"},
		{name: "first matching object", raw: `{example} {"subject":9} {"subject":null} {"subject":"first"} {"subject":"second"}`, want: "first"},
		{name: "nested JSON", raw: `{"commit":{"subject":"fix: handle nil","body":"Avoid panic."}}`, want: "fix: handle nil\n\nAvoid panic."},
		{name: "nested first matching object", raw: `{"subject":9,"commits":[{"subject":null},{"subject":"first"},{"subject":"second"}]}`, want: "first"},
		{name: "outer subject takes precedence", raw: `{"commit":{"subject":"inner"},"subject":"outer"}`, want: "outer"},
		{name: "braces in JSON strings", raw: `{"subject":"fix: handle {\"key\":1}","body":"Keep braces."}`, want: "fix: handle {\"key\":1}\n\nKeep braces."},
		{name: "body formatting", raw: `{"subject":"feat: index content","body":" Why this changed.\r\n\r\n- first\r\n- second\r\n\r\nRefs: #19 "}`, want: "feat: index content\n\nWhy this changed.\n\n- first\n- second\n\nRefs: #19"},
		{name: "multiline subject", raw: `{"subject":"fix: update cache\r\nKeep entries.\nKeep ordering.","body":"More details."}`, want: "fix: update cache\n\nKeep entries.\nKeep ordering.\n\nMore details."},
		{name: "optional body malformed", raw: `{"subject":"fix: update cache","body":[]}`, want: "fix: update cache"},
		{name: "plain title", raw: "  更新缓存  ", want: "更新缓存"},
		{name: "inline Chinese label", raw: "提交信息：修复缓存并发读写", want: "修复缓存并发读写"},
		{name: "inline English label and body", raw: "COMMIT MESSAGE: fix: sync cache\n\nKeep ordering.", want: "fix: sync cache\n\nKeep ordering."},
		{name: "inline guide and colon title", raw: "Here is the commit message: fix: handle this:\n\n- Keep ordering.", want: "fix: handle this:\n\n- Keep ordering."},
		{name: "scoped conventional title ending in colon", raw: "feat(commitmsg): support two backends:\n\n- ACP agents\n- Custom API providers", want: "feat(commitmsg): support two backends:\n\n- ACP agents\n- Custom API providers"},
		{name: "ordinary title ending in colon", raw: "新增后端支持：\n\n- ACP 代理\n- 自定义 API 提供商", want: "新增后端支持：\n\n- ACP 代理\n- 自定义 API 提供商"},
		{name: "generic title ending in colon", raw: "Result:\n\nRecord what changed.", want: "Result:\n\nRecord what changed."},
		{name: "strip only first guide", raw: "Here is the commit message:\n\nCommit message: preserve this title:\n\nKeep ordering.", want: "Commit message: preserve this title:\n\nKeep ordering."},
		{name: "plain Chinese guide", raw: "以下是提交信息：\r\n\r\n修复缓存\r\n保留排序\r\n\r\nRefs: #19\r\n\r\n希望这有帮助！", want: "修复缓存\n\n保留排序\n\nRefs: #19"},
		{name: "plain fenced", raw: "Result:\n```gitcommit\nfix: sync refs\n\nSigned-off-by: Test <test@example.com>\n```\nLet me know if you need more.", want: "fix: sync refs\n\nSigned-off-by: Test <test@example.com>"},
		{name: "gitcommit fence with arbitrary tail", raw: "Here is the commit message:\n\n```gitcommit\nfix: sync refs\n\nKeep ref ordering.\n```\nThis covers both repositories.", want: "fix: sync refs\n\nKeep ref ordering."},
		{name: "text fence with JSON in tail", raw: "```text\n修复缓存\n```\n说明：{\"subject\":\"discard this note\"}", want: "修复缓存"},
		{name: "keep nested fence and following body", raw: "```gitcommit\nfix: document usage\n\nExample:\n```sh\nmy-command\n```\n\nRefs: #19\n```\nFooter note.", want: "fix: document usage\n\nExample:\n```sh\nmy-command\n```\n\nRefs: #19"},
		{name: "outer fence with more backticks", raw: "````gitcommit\nfix: document usage\n\n```\nmy-command\n```\n````\nFooter note.", want: "fix: document usage\n\n```\nmy-command\n```"},
		{name: "plain brace", raw: "fix: escape {braces}\n\nDocument {paths}.", want: "fix: escape {braces}\n\nDocument {paths}."},
		{name: "exact size", raw: strings.Repeat("a", MaxRawOutputBytes), want: strings.Repeat("a", MaxRawOutputBytes)},
		{name: "empty", raw: " \r\n ", err: ErrEmptyOutput},
		{name: "empty stripped", raw: "```text\n```", err: ErrEmptyOutput},
		{name: "empty JSON", raw: `{"subject":" ", "body":" "}`, err: ErrEmptyOutput},
		{name: "raw NUL", raw: "fix: handle \x00", err: ErrInvalidOutput},
		{name: "decoded NUL", raw: `{"subject":"fix: handle","body":"\u0000"}`, err: ErrInvalidOutput},
		{name: "too long", raw: strings.Repeat(" ", MaxRawOutputBytes) + "a", err: ErrInvalidOutput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseOutput(tc.raw)
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Fatalf("output = %.200q, error = %v, want %.200q, %v", got, err, tc.want, tc.err)
			}
		})
	}
	if !errors.Is(ErrEmptyOutput, ErrInvalidOutput) {
		t.Fatal("empty output lost invalid output sentinel")
	}
}
