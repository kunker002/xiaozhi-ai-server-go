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
	// The first passage ends early so speech starts fast; the rest is grouped.
	want := []string{"你好呀，今天天气不错！", "我们去公园散步吧。最后一句"}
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

func TestSplitterGroupsSentences(t *testing.T) {
	s := NewSplitter()
	text := "好的。" + "今天是晴天，气温二十度左右，非常适合出门散步。" + "如果你想去公园，记得带上水和帽子；下午可能会有点晒。" +
		"晚上会降温，最好带一件外套。" + "\n\n" + "还有别的问题吗？"
	var got []string
	for _, r := range text {
		got = append(got, s.Push(string(r))...)
	}
	if rest := s.Flush(); rest != "" {
		got = append(got, rest)
	}
	want := []string{
		// Too short to speak alone, so it joins the next sentence.
		"好的。今天是晴天，气温二十度左右，非常适合出门散步。",
		// Grouped until the paragraph break.
		"如果你想去公园，记得带上水和帽子；下午可能会有点晒。晚上会降温，最好带一件外套。",
		"还有别的问题吗？",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
