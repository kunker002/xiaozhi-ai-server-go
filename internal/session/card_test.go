package session

import (
	"encoding/json"
	"testing"
)

func TestToolCard(t *testing.T) {
	s := &Session{m: &Manager{}}
	cases := []struct {
		result string
		want   bool
	}{
		{`{"video_id":"x","play_urls":{"flv":"http://a/live/x.flv"}}`, true},
		{`{"dock":{"sn":"D1","summary":{"mode":"空闲中"}}}`, true},
		{`{"media":[{"name":"DJI_0001.JPG","url":"https://oss.example.com/a/DJI_0001.JPG"}]}`, true},
		{`{"ok":true}`, false},
		{`北京 晴`, false},
		{`{"note":"see https://example.com/page"}`, false},
	}
	for _, c := range cases {
		card := s.toolCard("t", `{"sn":"D1"}`, c.result)
		if (card != nil) != c.want {
			t.Errorf("toolCard(%s) = %v, want card=%v", c.result, card, c.want)
			continue
		}
		if card == nil {
			continue
		}
		b, _ := json.Marshal(card)
		var back map[string]any
		if err := json.Unmarshal(b, &back); err != nil || back["type"] != "tool_card" || back["args"].(map[string]any)["sn"] != "D1" {
			t.Errorf("card JSON = %s", b)
		}
	}
	if s.toolCard("t", "not json", `{"summary":{}}`) == nil {
		t.Error("bad args should not drop the card")
	}
}
