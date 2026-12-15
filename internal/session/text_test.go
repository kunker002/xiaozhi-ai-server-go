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

func TestPromisesAction(t *testing.T) {
	for _, s := range []string{
		"我看下设备和任务的实际状态。我查一下默认机场和飞行器的实时情况，稍等。",
		"我查一下飞行器现在的实际位置和状态。",
		"好的，我先让它拍全景，再返航。正在执行全景拍摄，稍等一下。",
	} {
		if !PromisesAction(s) {
			t.Errorf("PromisesAction(%q) = false", s)
		}
	}
	for _, s := range []string{"", "现在是下午三点。", "飞行器在机场里，电量百分之八十。", "我先让飞行器起飞到位，你看可以吗？"} {
		if PromisesAction(s) {
			t.Errorf("PromisesAction(%q) = true", s)
		}
	}
}
