package helps

import "testing"

const composerSample = "Let me check.\n<｜tool▁calls▁begin｜>\n<｜tool▁call▁begin｜>\nget_weather\n<｜tool▁sep｜>city\nParis\n<｜tool▁sep｜>days\n3\n<｜tool▁sep｜>opts\n{ \"units\": \"c\" }\n<｜tool▁call▁end｜>\n<｜tool▁call▁begin｜>\nping\n<｜tool▁sep｜>host example.com\n<｜tool▁call▁end｜>\n<｜tool▁calls▁end｜>\nDone."

func TestParseCursorComposerToolCalls(t *testing.T) {
	content, calls := ParseCursorComposerToolCalls(composerSample)
	if content != "Let me check.\n\nDone." {
		t.Fatalf("content = %q", content)
	}
	if len(calls) != 2 {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].Name != "get_weather" || calls[0].Arguments != `{"city":"Paris","days":3,"opts":{"units":"c"}}` {
		t.Fatalf("call 0 = %+v", calls[0])
	}
	if calls[1].Name != "ping" || calls[1].Arguments != `{"host":"example.com"}` {
		t.Fatalf("call 1 = %+v", calls[1])
	}
	if c, none := ParseCursorComposerToolCalls("plain"); c != "plain" || none != nil {
		t.Fatal("plain text changed")
	}
}

func TestCursorComposerStreamHoldsBackMarkers(t *testing.T) {
	var s CursorComposerStream
	var emitted string
	for _, cut := range []int{8, 15, 20, 60, len(composerSample)} {
		delta, ready, calls := s.Feed(composerSample[:cut])
		emitted += delta
		if ready {
			if len(calls) != 2 {
				t.Fatalf("calls = %+v", calls)
			}
		}
	}
	if emitted != "Let me check.\n" {
		t.Fatalf("emitted = %q", emitted)
	}
	if !s.Done {
		t.Fatal("stream not done")
	}
	var p CursorComposerStream
	if d, _, _ := p.Feed("hello <｜to"); d != "hello " {
		t.Fatalf("partial marker leaked: %q", d)
	}
}
