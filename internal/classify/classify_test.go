package classify

import "testing"

func TestDetect(t *testing.T) {
	cases := []struct {
		name   string
		sample string
		want   string
	}{
		{"pytest-summary", "============================= test session starts ==============================\ncollected 10 items\nFAILED tests/test_a.py::test_x - AssertionError\n========================= 1 failed, 9 passed in 1.20s =========================", KindPytest},
		{"pytest-progress", "tests/test_a.py::test_x PASSED [ 50%]\ntests/test_a.py::test_y FAILED [100%]", KindPytest},
		{"jest", "PASS src/a.test.js\nFAIL src/b.test.js\n  ● rejects expired token\nTests:       1 failed, 5 passed, 6 total\nTest Suites: 1 failed, 1 passed, 2 total", KindJest},
		{"gotest", "=== RUN   TestA\n--- FAIL: TestA (0.00s)\n    a_test.go:10: boom\nFAIL\nexample.com/a 0.01s", KindGotest},
		{"cargo", "   Compiling shop v0.1.0\nerror[E0308]: mismatched types\ntest result: FAILED. 1 passed; 1 failed", KindCargo},
		{"stack-python", "Traceback (most recent call last):\n  File \"/a.py\", line 1, in <module>\nKeyError: 'x'", KindStack},
		{"stack-java", "Exception in thread \"main\" java.lang.RuntimeException: boom\n\tat com.foo.Main.main(Main.java:10)", KindStack},
		{"diff", "diff --git a/x.go b/x.go\n--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-old\n+new", KindDiff},
		{"json-object", "{\n  \"a\": 1\n}", KindJSON},
		{"json-array", "[{\"id\": 1}, {\"id\": 2}]", KindJSON},
		{"log-timestamps", "2026-12-26 10:00:01 INFO start\n2026-12-26 10:00:02 ERROR db down\n2026-12-26 10:00:03 INFO retry", KindLog},
		{"log-level", "level=info msg=started\nlevel=error msg=boom\nlevel=warn msg=slow", KindLog},
		{"text", "hello world\nthis is plain output\nnothing special", KindText},
		{"bracket-log-not-json", "[INFO] starting\n[WARN] slow\n[ERROR] failed", KindLog},
		{"bracket-year-not-json", "[2026-12-26 10:00:00] 信息 启动服务\n[2026-12-26 10:00:01] 错误 连接失败", KindLog},
	}
	for _, c := range cases {
		if got := Detect(c.sample); got != c.want {
			t.Errorf("%s: Detect = %q, want %q", c.name, got, c.want)
		}
	}
}
