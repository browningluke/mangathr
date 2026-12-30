package utils

import "testing"

func TestChapterSortNum(t *testing.T) {
	for in, want := range map[string]float64{"12": 12, "2.5": 2.5, "69.69.69": 69.69, "12a": 12, "Extra": 0, "": 0} {
		if got := ChapterSortNum(in); got != want {
			t.Errorf("ChapterSortNum(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestPadString(t *testing.T) {
	for in, want := range map[string]string{"1": "001", "1.5": "001.5", "1234": "1234", "69.69.69": "069.69.69", "69.69": "069.69", "": "000"} {
		if got := PadString(in, 3); got != want {
			t.Errorf("PadString(%q, 3) = %q, want %q", in, got, want)
		}
	}
}
