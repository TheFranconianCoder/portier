package version

import "testing"

func TestCompare(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0},
		{"1.2", "1.2.0", 0},
		{"1.2.4", "1.2.3", 1},
		{"1.2.3", "1.3.0", -1},
		{"v2.0.0", "1.9.9", 1},
		{"dev", "9.9.9", 0},
	}
	for _, tt := range tests {
		if got := Compare(tt.a, tt.b); got != tt.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestAtLeast(t *testing.T) {
	if !AtLeast("1.2.3", "1.2.0") {
		t.Fatal("1.2.3 should satisfy 1.2.0")
	}
	if AtLeast("1.1.9", "1.2.0") {
		t.Fatal("1.1.9 should not satisfy 1.2.0")
	}
	if !AtLeast("dev", "9.9.9") {
		t.Fatal("a development build is always accepted")
	}
}
