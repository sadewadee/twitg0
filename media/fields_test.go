package media

import "testing"

func TestParseKeepsEveryPart(t *testing.T) {
	m := Parse(nil, map[string]any{
		"type":          "photo",
		"sizes":         map[string]any{"large": map[string]any{"w": 2048.0, "h": 1024.0}},
		"original_info": map[string]any{"width": 4096.0, "height": 2048.0, "focus_rects": []any{map[string]any{"x": 0.0}}},
		"features":      map[string]any{"large": map[string]any{"faces": []any{}}},
	})
	if m.Sizes["large"] == nil || m.OriginalInfo["width"] != 4096.0 || len(m.FocusRects) != 1 || m.Features["large"] == nil {
		t.Errorf("photo parts: %+v", m)
	}
	if m.Width != 4096 || m.Height != 2048 || m.VideoInfo != nil {
		t.Errorf("dimensions %dx%d, video_info %v", m.Width, m.Height, m.VideoInfo)
	}
	v := Parse(nil, map[string]any{"type": "video", "video_info": map[string]any{"duration_millis": 1500.0}})
	if v.VideoInfo["duration_millis"] != 1500.0 || v.DurationMillis != 1500 {
		t.Errorf("video_info: %+v", v.VideoInfo)
	}
}
