package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestOutputCopyText(t *testing.T) {
	timeIDs := map[uint64]bool{1: true, 3: true}
	tests := []struct {
		name  string
		parts []ui.SelectedText
		want  string
	}{
		{"none", nil, ""},
		{"whole lines", []ui.SelectedText{
			{ID: 1, Text: "21:24:05", End: 8},
			{ID: 2, Text: "已打开文件夹 /a", End: 9},
			{ID: 3, Text: "21:24:10", End: 8},
			{ID: 4, Text: "已索引 229 个文件", End: 11},
		}, "21:24:05 已打开文件夹 /a\n21:24:10 已索引 229 个文件"},
		{"starts mid message", []ui.SelectedText{
			{ID: 2, Text: "已打开文件夹 /a", Start: 7, End: 9},
			{ID: 3, Text: "21:24:10", End: 8},
			{ID: 4, Text: "已索引 229 个文件", End: 3},
		}, "/a\n21:24:10 已索引"},
		{"partial timestamp", []ui.SelectedText{
			{ID: 3, Text: "21:24:10", Start: 6, End: 8},
		}, "10"},
		{"out of range clamps", []ui.SelectedText{
			{ID: 4, Text: "abc", Start: 5, End: 9},
		}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := outputCopyText(tt.parts, timeIDs); got != tt.want {
				t.Fatalf("outputCopyText() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOutputAppendFollowsOnlyAtEnd(t *testing.T) {
	var o outputState
	now := time.Now()
	o.append(outputApp, now, false, "first")
	if !o.tail {
		t.Fatal("append at the end should follow the new entry")
	}

	o.tail = false
	o.scroll.MaxY, o.scroll.Y = 400, 100
	o.append(outputApp, now, false, "second")
	if o.tail {
		t.Fatal("append while scrolled up must not move the view")
	}

	o.append(outputGit, now, false, "other channel")
	o.scroll.Y = 400
	o.append(outputGit, now, false, "other channel again")
	if o.tail {
		t.Fatal("append to a hidden channel must not move the view")
	}

	o.append(outputApp, now, false, "third")
	if !o.tail {
		t.Fatal("append at the end should follow the new entry")
	}

	o.clear(outputApp)
	if o.tail || o.scroll.Y != 0 || len(o.lines(outputApp)) != 0 {
		t.Fatalf("clear left tail=%v y=%v lines=%d", o.tail, o.scroll.Y, len(o.lines(outputApp)))
	}
}
