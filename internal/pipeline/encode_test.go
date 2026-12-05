package pipeline

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"media-watcher/internal/config"
)

func needFFmpeg(t *testing.T) {
	t.Helper()
	for _, b := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(b); err != nil {
			t.Skip("ffmpeg/ffprobe nicht installiert")
		}
	}
}

// makeSample erzeugt ein kurzes Video mit 2 Tonspuren und 1 Untertitel.
func makeSample(t *testing.T, path, vcodec string) {
	t.Helper()
	srt := filepath.Join(t.TempDir(), "s.srt")
	os.WriteFile(srt, []byte("1\n00:00:00,000 --> 00:00:01,500\nHallo\n"), 0o644)
	sub := "srt"
	if filepath.Ext(path) == ".mp4" {
		sub = "mov_text"
	}
	args := []string{"-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=25:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=880:duration=2",
		"-i", srt,
		"-map", "0", "-map", "1", "-map", "2", "-map", "3",
		"-c:v", vcodec, "-c:a", "aac", "-c:s", sub,
		"-metadata:s:a:0", "language=ger", "-metadata:s:a:1", "language=eng", path}
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("sample: %v\n%s", err, out)
	}
}

func testPipeline(t *testing.T) *Pipeline {
	cfg := config.Default()
	return New(cfg, nil, discard, nil)
}

func fastX265() config.Encode {
	e := config.Default().Profiles["movie"].Encode
	e.Mode = config.EncodeX265
	e.Preset = "ultrafast"
	e.CRF = 30
	e.KeepIfLarger = false
	return e
}

func countStreams(t *testing.T, file string) (video string, audio, subs int) {
	pr, err := probe(context.Background(), "ffprobe", file)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range pr.Streams {
		switch s.CodecType {
		case "video":
			video = s.CodecName
		case "audio":
			audio++
		case "subtitle":
			subs++
		}
	}
	return
}

func TestEncodeKeepsAllStreams(t *testing.T) {
	needFFmpeg(t)
	for _, ext := range []string{".mkv", ".mp4"} {
		t.Run(ext, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "Movie.2024.German.DL.1080p.x264-GRP"+ext)
			makeSample(t, src, "libx264")
			p := testPipeline(t)
			dst, err := p.encodeFile(context.Background(), discard, fastX265(), src)
			if err != nil {
				t.Fatal(err)
			}
			if filepath.Ext(dst) != ".mkv" {
				t.Fatalf("Ziel sollte .mkv sein: %s", dst)
			}
			if ext != ".mkv" {
				if _, err := os.Stat(src); !os.IsNotExist(err) {
					t.Fatal("Original sollte gelöscht sein")
				}
			}
			v, a, s := countStreams(t, dst)
			if v != "hevc" || a != 2 || s != 1 {
				t.Fatalf("erwartet hevc/2 Audio/1 Sub, bekommen %s/%d/%d", v, a, s)
			}
			if _, err := os.Stat(dst[:len(dst)-4] + encodeTmpSuffix); !os.IsNotExist(err) {
				t.Fatal("Temp-Datei übrig")
			}
		})
	}
}

func TestEncodeSkipsHEVC(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "a.mkv")
	makeSample(t, src, "libx265")
	before, _ := os.Stat(src)
	dst, err := testPipeline(t).encodeFile(context.Background(), discard, fastX265(), src)
	if err != nil || dst != src {
		t.Fatalf("sollte übersprungen werden: %v %s", err, dst)
	}
	after, _ := os.Stat(src)
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("Datei wurde verändert")
	}
}

func TestEncodeKeepIfLarger(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "a.mkv")
	makeSample(t, src, "libx264")
	enc := fastX265()
	enc.CRF = 0 // verlustfrei -> sicher größer
	enc.KeepIfLarger = true
	dst, err := testPipeline(t).encodeFile(context.Background(), discard, enc, src)
	if err != nil {
		t.Fatal(err)
	}
	if v, _, _ := countStreams(t, dst); v != "h264" {
		t.Fatalf("Original sollte bleiben, ist aber %s", v)
	}
}

func TestEncodeDecisionHDR(t *testing.T) {
	enc := fastX265()
	pr := probeResult{Streams: []probeStream{{Index: 0, CodecType: "video", CodecName: "h264", ColorTransfer: "smpte2084"}}}
	if ok, _, _ := encodeDecision(enc, pr); ok {
		t.Fatal("HDR sollte übersprungen werden")
	}
	enc.SkipHDR = false
	if ok, _, _ := encodeDecision(enc, pr); !ok {
		t.Fatal("mit skip_hdr=false sollte encodiert werden")
	}
}
