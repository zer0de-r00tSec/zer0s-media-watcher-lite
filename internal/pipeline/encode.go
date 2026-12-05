package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"media-watcher/internal/config"
)

type probeStream struct {
	Index         int    `json:"index"`
	CodecType     string `json:"codec_type"`
	CodecName     string `json:"codec_name"`
	ColorTransfer string `json:"color_transfer"`
	Disposition   struct {
		AttachedPic int `json:"attached_pic"`
	} `json:"disposition"`
	SideData []struct {
		Type string `json:"side_data_type"`
	} `json:"side_data_list"`
}

type probeResult struct {
	Streams []probeStream `json:"streams"`
	Format  struct {
		Duration string `json:"duration"`
		Size     string `json:"size"`
	} `json:"format"`
}

func (p probeResult) duration() float64 {
	d, _ := strconv.ParseFloat(p.Format.Duration, 64)
	return d
}

// mainVideo liefert den ersten echten Videostream (kein Cover-Bild).
func (p probeResult) mainVideo() (probeStream, bool) {
	for _, s := range p.Streams {
		if s.CodecType == "video" && s.Disposition.AttachedPic == 0 {
			return s, true
		}
	}
	return probeStream{}, false
}

func (s probeStream) isHDR() bool {
	switch s.ColorTransfer {
	case "smpte2084", "arib-std-b67":
		return true
	}
	for _, sd := range s.SideData {
		t := strings.ToLower(sd.Type)
		if strings.Contains(t, "dovi") || strings.Contains(t, "dolby vision") {
			return true
		}
	}
	return false
}

func probe(ctx context.Context, ffprobe, file string) (probeResult, error) {
	var pr probeResult
	out, err := runCmd(ctx, discard, "", ffprobe, "-v", "error", "-print_format", "json",
		"-show_streams", "-show_format", file)
	if err != nil {
		return pr, err
	}
	if err := json.Unmarshal([]byte(out), &pr); err != nil {
		return pr, fmt.Errorf("ffprobe-Ausgabe unlesbar: %w", err)
	}
	return pr, nil
}

// encodeDecision prüft, ob eine Datei encodiert werden soll. reason erklärt ein Überspringen.
func encodeDecision(enc config.Encode, pr probeResult) (ok bool, video probeStream, reason string) {
	if enc.Mode == config.EncodeNever {
		return false, video, "Profil: nie encodieren"
	}
	v, found := pr.mainVideo()
	if !found {
		return false, v, "kein Videostream"
	}
	for _, c := range enc.SkipCodecs {
		if strings.EqualFold(c, v.CodecName) {
			return false, v, "bereits " + v.CodecName
		}
	}
	if enc.SkipHDR && v.isHDR() {
		return false, v, "HDR/Dolby Vision – Original bleibt erhalten"
	}
	return true, v, ""
}

// buildEncodeArgs erzeugt die ffmpeg-Argumente. Alle Streams (alle Tonspuren,
// Untertitel, Kapitel, Anhänge) werden übernommen, nur das Hauptvideo wird neu encodiert.
func buildEncodeArgs(enc config.Encode, pr probeResult, video probeStream, src, dst string) []string {
	args := []string{"-hide_banner", "-nostdin", "-nostats", "-loglevel", "error", "-y"}
	if enc.Threads > 0 {
		dec := enc.Threads / 2
		if dec < 2 {
			dec = 2
		}
		args = append(args, "-threads", strconv.Itoa(dec)) // Decoder
	}
	args = append(args, "-i", src, "-map", "0")
	// Streams, die MKV nicht aufnehmen kann (z.B. MP4-Timecode/Data), ausschließen
	for _, s := range pr.Streams {
		if s.CodecType == "data" {
			args = append(args, "-map", fmt.Sprintf("-0:%d", s.Index))
		}
	}
	args = append(args, "-map_metadata", "0", "-map_chapters", "0", "-c", "copy")
	for _, s := range pr.Streams {
		if s.CodecType == "subtitle" && s.CodecName == "mov_text" {
			args = append(args, fmt.Sprintf("-c:%d", s.Index), "srt")
		}
	}
	vi := strconv.Itoa(video.Index)
	switch enc.Mode {
	case config.EncodeNVENC:
		preset := enc.NvencPreset
		if preset == "" {
			preset = "p7"
		}
		args = append(args, "-c:"+vi, "hevc_nvenc", "-preset:"+vi, preset, "-tune:"+vi, "hq",
			"-rc:"+vi, "vbr", "-cq:"+vi, strconv.Itoa(enc.NvencCQ), "-b:"+vi, "0",
			"-spatial-aq:"+vi, "1")
		if enc.TenBit {
			args = append(args, "-pix_fmt:"+vi, "p010le")
		}
	default: // x265
		args = append(args, "-c:"+vi, "libx265", "-preset:"+vi, enc.Preset, "-crf:"+vi, strconv.Itoa(enc.CRF))
		if enc.Tune != "" {
			args = append(args, "-tune:"+vi, enc.Tune)
		}
		if enc.TenBit {
			args = append(args, "-pix_fmt:"+vi, "yuv420p10le")
		}
		params := "log-level=error"
		if enc.Threads > 0 {
			params += ":pools=" + strconv.Itoa(enc.Threads)
		}
		args = append(args, "-x265-params", params)
	}
	args = append(args, enc.ExtraArgs...)
	args = append(args, "-max_muxing_queue_size", "4096", "-f", "matroska", dst)
	return args
}

// encodeFile encodiert eine Datei und ersetzt das Original nur, wenn das Ergebnis
// vollständig (Laufzeit) und kleiner ist. Liefert den neuen Pfad (Endung .mkv).
func (p *Pipeline) encodeFile(ctx context.Context, jobLog logger, enc config.Encode, src string) (string, error) {
	pr, err := probe(ctx, p.cfg.Tools.FFprobe, src)
	if err != nil {
		return src, err
	}
	ok, video, reason := encodeDecision(enc, pr)
	if !ok {
		jobLog.Info("Encode übersprungen", "file", baseName(src), "grund", reason)
		return src, nil
	}
	tmp := strings.TrimSuffix(src, extOf(src)) + encodeTmpSuffix
	_ = os.Remove(tmp)
	args := buildEncodeArgs(enc, pr, video, src, tmp)
	jobLog.Info("Encode startet", "file", baseName(src), "codec", video.CodecName, "mode", enc.Mode)
	bin := p.cfg.Tools.FFmpeg
	if p.cfg.EncodeNice > 0 {
		if nice, err := exec.LookPath("nice"); err == nil {
			args = append([]string{"-n", strconv.Itoa(p.cfg.EncodeNice), bin}, args...)
			bin = nice
		}
	}
	if _, err := runCmd(ctx, p.log, "", bin, args...); err != nil {
		_ = os.Remove(tmp)
		return src, err
	}
	out, err := probe(ctx, p.cfg.Tools.FFprobe, tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return src, fmt.Errorf("Ergebnis nicht prüfbar: %w", err)
	}
	if d0, d1 := pr.duration(), out.duration(); d0 > 0 && math.Abs(d0-d1) > math.Max(2, d0*0.01) {
		_ = os.Remove(tmp)
		return src, fmt.Errorf("Laufzeit weicht ab (%.1fs statt %.1fs) – Original behalten", d1, d0)
	}
	si, _ := os.Stat(src)
	ti, _ := os.Stat(tmp)
	if enc.KeepIfLarger && si != nil && ti != nil && ti.Size() >= si.Size() {
		_ = os.Remove(tmp)
		jobLog.Info("Encode nicht kleiner – Original behalten", "file", baseName(src))
		return src, nil
	}
	dst := strings.TrimSuffix(src, extOf(src)) + ".mkv"
	if err := os.Remove(src); err != nil {
		return src, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return src, err
	}
	if si != nil && ti != nil {
		jobLog.Info("Encode fertig", "file", baseName(dst),
			"vorher_mb", si.Size()>>20, "nachher_mb", ti.Size()>>20)
	}
	return dst, nil
}
