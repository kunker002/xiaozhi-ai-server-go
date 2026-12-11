package session

import (
	"reflect"
	"testing"
)

func TestSplitter(t *testing.T) {
	s := NewSplitter()
	var got []string
	for _, chunk := range []string{"你好呀，今天", "天气不错！**我们**去公园", "散步吧。最后一句"} {
		got = append(got, s.Push(chunk)...)
	}
	if rest := s.Flush(); rest != "" {
		got = append(got, rest)
	}
	want := []string{"你好呀，今天天气不错！", "我们去公园散步吧。", "最后一句"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCleanForSpeech(t *testing.T) {
	if got := CleanForSpeech("😊 好的 # "); got != "好的" {
		t.Fatalf("got %q", got)
	}
	if got := CleanForSpeech("。！"); got != "" {
		t.Fatalf("got %q", got)
	}
}
