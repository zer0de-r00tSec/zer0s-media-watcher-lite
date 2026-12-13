package fetch

import (
	"reflect"
	"strings"
	"testing"

	"media-watcher/internal/release"
)

func TestPickSeason(t *testing.T) {
	orig := release.Parse("Some.Show.S01E07.German.DL.720p.WebHD.H264-GRP")
	german := func(n string) bool { return strings.Contains(strings.ToLower(n), "german") }
	names := []string{
		"Some.Show.S01E07.German.DL.720p.WebHD.H264-GRP",
		"Some.Show.S01E01.German.DL.720p.WebHD.H264-GRP",
		"Some.Show.S01E01.German.DL.1080p.WEB.H264-OTHER",
		"Some.Show.S01E02.German.DL.1080p.WEB.H264-OTHER",
		"Some.Show.S01E03.ENGLISH.1080p.WEB.H264-X",
		"Some.Show.S02E01.German.DL.720p.WebHD.H264-GRP",
		"Other.Show.S01E01.German.DL.720p.WebHD.H264-GRP",
		"[NUKED]-Some.Show.S01E04.German.DL.720p.WebHD.H264-GRP",
	}
	got := pickSeason(orig, names, german, true)
	want := []string{
		"Some.Show.S01E01.German.DL.720p.WebHD.H264-GRP",
		"Some.Show.S01E02.German.DL.1080p.WEB.H264-OTHER",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	// Pack vorhanden -> nur der Pack
	got = pickSeason(orig, append(names, "Some.Show.S01.German.DL.720p.WebHD.H264-GRP"), german, true)
	if len(got) != 1 || !strings.Contains(got[0], ".S01.German") {
		t.Fatalf("Pack erwartet, got %v", got)
	}
}
