package updater

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"holdexar/hostkit"
	"holdexar/server-go/internal/updatebundle"
)

func (s *Service) cancelled(ctx context.Context) bool {
	s.progress.mu.Lock()
	defer s.progress.mu.Unlock()
	return s.progress.data.cancel || ctx.Err() != nil
}

// Only an exact source-to-target edge from the verified release can be selected.
func (s *Service) selectDelta(tag string, release map[string]any, fullSize int64) (name, sha string, size int64) {
	from, to := hostkit.VersionFromTag(s.Version), hostkit.VersionFromTag(tag)
	name = updatebundle.Name(from, to)
	if name == "" || stringOf(release["version"]) != to {
		return "", "", 0
	}
	deltas, _ := release["deltas"].(map[string]any)
	d, _ := deltas[from].(map[string]any)
	size, ok := int64Of(d["size"])
	sha = stringOf(d["sha256"])
	if !ok || size <= 0 || size >= fullSize || size > 128<<20 || !hex64Re.MatchString(sha) || d["format"] != updatebundle.Format || d["name"] != name || d["to"] != to || d["from"] != from {
		return "", "", 0
	}
	if _, err := hostkit.VersionDir(s.InstallRoot, from); err != nil {
		return "", "", 0
	}
	return name, sha, size
}

func (s *Service) tryDelta(ctx context.Context, staging, tag string, release map[string]any, fullSize int64, files map[string]string) bool {
	name, sha, size := s.selectDelta(tag, release, fullSize)
	if name == "" {
		return false
	}
	from, to := hostkit.VersionFromTag(s.Version), hostkit.VersionFromTag(tag)
	part := filepath.Join(staging, "delta-"+sha+".part")
	s.progress.set(func() {
		s.progress.data.total = size
		s.progress.data.received = min(size, fileSizeOrZero(part))
	})
	_, msg := s.fetchAsset(ctx, part, tag, sha, name, size, 1)
	if s.cancelled(ctx) {
		return false
	}
	defer os.Remove(part)
	if msg == "" {
		s.progress.set(func() { s.progress.data.phase = "verify" })
		err := s.restoreDelta(ctx, part, staging, from, to, sha, size, files)
		if err == nil {
			if s.Log != nil {
				s.Log("差量还原完成 │ %s → %s，下载 %d 字节", from, to, size)
			}
			return true
		}
		msg = err.Error()
	}
	if s.cancelled(ctx) {
		return false
	}
	if s.Log != nil {
		s.Log("差量不可用，改用完整安装包 │ %s", msg)
	}
	s.progress.set(func() {
		s.progress.data.total = fullSize
		s.progress.data.speed = 0
		s.progress.data.channel = ""
		s.progress.data.received = 0
		s.progress.data.percent = float64(0)
		s.progress.data.phase = "probe"
	})
	return false
}

func (s *Service) restoreDelta(ctx context.Context, part, staging, from, to, sha string, size int64, files map[string]string) error {
	data, err := updatebundle.ReadPatch(part, size, sha)
	if err != nil {
		return err
	}
	s.progress.set(func() { s.progress.data.phase = "extract" })
	dest := filepath.Join(staging, appPayloadDir)
	if err := os.RemoveAll(dest); err != nil {
		return err
	}
	if err := updatebundle.Restore(ctx, s.InstallRoot, dest, from, to, files, data, maxExtractBytes); err != nil {
		_ = os.RemoveAll(dest)
		return fmt.Errorf("差量还原失败: %w", err)
	}
	return nil
}
