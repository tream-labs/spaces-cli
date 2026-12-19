package selfupdate

import "testing"

func TestChecksumForFindsTheNamedFile(t *testing.T) {
	sums := "aaa111  space_darwin_arm64\nbbb222  space_linux_amd64\nccc333 *space_darwin_amd64\n"

	for name, want := range map[string]string{
		"space_darwin_arm64": "aaa111",
		"space_linux_amd64":  "bbb222",
		"space_darwin_amd64": "ccc333",
	} {
		got, err := checksumFor(sums, name)
		if err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", name, got, err, want)
		}
	}
	if _, err := checksumFor(sums, "space_windows_amd64"); err == nil {
		t.Error("expected an error for a platform with no build")
	}
}

func TestAssetName(t *testing.T) {
	if got := AssetName("darwin", "arm64"); got != "space_darwin_arm64" {
		t.Errorf("got %q", got)
	}
}
