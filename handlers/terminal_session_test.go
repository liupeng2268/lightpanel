package handlers

import "testing"

func TestRingBufferDropsOldestOnOverflow(t *testing.T) {
	rb := newRingBuffer(4)
	rb.write([]byte("abcd")) // 填满：a b c d
	rb.write([]byte("ef"))   // 每写一个字节丢一个最旧：b c d e → c d e f
	got := rb.bytes()
	if len(got) != 4 {
		t.Fatalf("缓冲应恒为 4 字节，实际 %d", len(got))
	}
	if string(got) != "cdef" {
		t.Fatalf("丢最旧后应为 cdef，实际 %q", got)
	}
}

func TestRingBufferResizeRejectsInvalidDims(t *testing.T) {
	// resize 防御分支：rows/cols 非法时必须直接返回，不能 panic。
	s := &terminalSession{}
	s.resize(nil, 0, 0)         // 尺寸为 0
	s.resize(nil, -5, -5)       // 负数
	s.resize(nil, 99999, 99999) // 越界
	s.resize(nil, 0, 80)        // rows 为 0
	s.resize(nil, 24, 0)        // cols 为 0
	// 合法尺寸落到 Setsize，ptmx 为 nil 会 panic，故跳过；真实路径由沙盒验证。
}

func TestResolveWinsize(t *testing.T) {
	cases := []struct {
		name     string
		rows     int
		cols     int
		wantRows uint16
		wantCols uint16
	}{
		{"合法尺寸原样返回", 40, 46, 40, 46},
		{"缺失尺寸回退默认", 0, 0, defaultTerminalRows, defaultTerminalCols},
		{"rows 为 0 回退默认", 0, 80, defaultTerminalRows, defaultTerminalCols},
		{"cols 为 0 回退默认", 24, 0, defaultTerminalRows, defaultTerminalCols},
		{"负值回退默认", -1, -1, defaultTerminalRows, defaultTerminalCols},
		{"rows 越界回退默认", 501, 80, defaultTerminalRows, defaultTerminalCols},
		{"cols 越界回退默认", 24, 1001, defaultTerminalRows, defaultTerminalCols},
		{"边界值合法", 500, 1000, 500, 1000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotRows, gotCols := resolveWinsize(c.rows, c.cols)
			if gotRows != c.wantRows || gotCols != c.wantCols {
				t.Fatalf("resolveWinsize(%d,%d) = (%d,%d)，期望 (%d,%d)",
					c.rows, c.cols, gotRows, gotCols, c.wantRows, c.wantCols)
			}
		})
	}
}
