package main

import (
	"regexp"
	"strings"
	"testing"
)

const validPass = `{"verdict":"PASS","summary":"verified","findings":[]}`
const validFail = `{"verdict":"FAIL","summary":"error","findings":[{"id":"R1","severity":"high","file":"gate.sh","line":1,"problem":"Off by one","evidence":"deny at 18","recommendation":"use -ge","blocking":true}]}`

func TestStructured(t *testing.T) {
	for _, raw := range []string{validPass, validFail} {
		if _, err := parseResult([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"PASS", "", validPass + "{}", validPass[:len(validPass)-1],
		strings.Replace(validPass, "[]", "null", 1), strings.Replace(validPass, "PASS", "FAIL", 1),
		strings.Replace(validPass, "{", `{"verdict":"FAIL",`, 1), strings.Replace(validPass, "{", `{"other":true,`, 1),
		strings.Replace(validFail, "FAIL", "PASS", 1), strings.Replace(validFail, "true", "false", 1),
		strings.Replace(validFail, "true", "null", 1), strings.Replace(validFail, "high", "insane", 1),
		strings.Replace(validFail, "line\":1", "line\":0", 1)} {
		if _, err := parseResult([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestEvidence(t *testing.T) {
	zero, one := 0, 1
	for _, tc := range []struct {
		read, test, output string
		code               *int
		ok                 bool
	}{
		{"/bin/zsh -lc 'cat -- gate.sh'", "sh test.sh", "OK", &zero, true},
		{"cat -- gate.sh", "echo sh test.sh", "OK", &zero, false},
		{"cat -- gate.sh", "sh test.sh", "skipped", &zero, false},
		{"cat -- gate.sh", "sh test.sh", "OK", &one, false},
		{"cat -- gate.sh", "sh test.sh", "OK", nil, false},
		{"echo source", "sh test.sh", "OK", &zero, false},
	} {
		a := audit{read: "cat -- gate.sh", test: "sh test.sh", pass: regexp.MustCompile("^OK$")}
		a.record(reviewItem{Type: "commandExecution", Command: tc.read, Status: "completed", ExitCode: &zero})
		a.record(reviewItem{Type: "commandExecution", Command: tc.test, Status: "completed", ExitCode: tc.code, AggregatedOutput: tc.output})
		a.Completed = true
		err := validate(a.evidence, verdict{Verdict: "PASS"})
		if (err == nil) != tc.ok {
			t.Fatalf("%+v: %v", tc, err)
		}
	}
}
