package hubserver

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/instances"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/state"
)

const (
	instanceArchiveKind    = "cage-instance"
	instanceArchiveVersion = 1
)

type instanceArchiveFormat struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	Name    string `json:"name"`
	ID      string `json:"id"`
	VM      string `json:"vm"`
	Created string `json:"created,omitempty"`
	// Group and Tags travel with the instance; an older package has neither.
	Group string   `json:"group,omitempty"`
	Tags  []string `json:"tags,omitempty"`
}

var instanceExportFiles = map[string]bool{
	"guest-profile.json":   true,
	"workbench.json":       true,
	"network-intent.json":  true,
	"initialization.json":  true,
	"default-plugins.json": true,
	"features.json":        true,
	"resource-limits.json": true,
}

func (s *Server) instanceExport(w http.ResponseWriter, r *http.Request) {
	inst, err := s.Instances.Resolve(r.PathValue("id"))
	if err != nil || inst.ID != r.PathValue("id") {
		http.NotFound(w, r)
		return
	}
	if err := s.Instances.WithStopped(r.Context(), inst.ID, func(locked instances.Instance) error {
		s.exportStoppedInstance(w, locked)
		return nil
	}); err != nil {
		requestError(w, err)
	}
}

func (s *Server) exportStoppedInstance(w http.ResponseWriter, inst instances.Instance) {
	profile := s.Instances.Profile(inst)
	vmName := cage.InstanceName(profile, cage.EnvironmentDir(profile))
	vmRoot, err := cage.ProfileLimaHome(profile, false)
	if err != nil {
		requestError(w, err)
		return
	}
	vmRoot = filepath.Join(vmRoot, vmName)
	if _, err := os.Stat(filepath.Join(vmRoot, "lima.yaml")); err != nil {
		requestError(w, errors.New("实例还没有虚拟机，无法导出"))
		return
	}
	config, err := cage.Load(s.Instances.ConfigPath(inst))
	if err != nil {
		requestError(w, err)
		return
	}
	config.ProxyURL, config.ProxyRevision = "", ""
	configData, err := json.Marshal(config)
	if err != nil {
		requestError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-cageenv")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.cageenv"`, inst.ID))
	w.Header().Set("Cache-Control", "no-store")
	tw := tar.NewWriter(w)
	defer tw.Close()
	digests := map[string]string{}
	if err := writeArchiveJSON(tw, "format.json", instanceArchiveFormat{
		Format: instanceArchiveKind, Version: instanceArchiveVersion,
		Name: inst.Name, ID: inst.ID, VM: vmName, Created: inst.Created,
		Group: inst.Group, Tags: inst.Tags,
	}); err != nil {
		diagnostics.Log("error", "hub", "导出实例清单失败："+err.Error())
		return
	}
	for name := range instanceExportFiles {
		src := filepath.Join(profile, name)
		if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := writeArchiveFile(tw, "profile/"+name, src, digests); err != nil {
			diagnostics.Log("error", "hub", "导出实例文件失败："+err.Error())
			return
		}
	}
	const configName = "profile/config.json"
	if err := tw.WriteHeader(&tar.Header{Name: configName, Size: int64(len(configData)), Mode: 0o600}); err != nil {
		diagnostics.Log("error", "hub", "导出实例配置失败："+err.Error())
		return
	}
	if _, err := tw.Write(configData); err != nil {
		diagnostics.Log("error", "hub", "导出实例配置失败："+err.Error())
		return
	}
	digests[configName] = archiveDigest(configData)
	if err := walkArchiveTree(tw, filepath.Join(profile, "plugins"), "profile/plugins", digests); err != nil {
		diagnostics.Log("error", "hub", "导出插件失败："+err.Error())
		return
	}
	if err := walkArchiveTree(tw, vmRoot, "vm", digests); err != nil {
		diagnostics.Log("error", "hub", "导出虚拟机失败："+err.Error())
		return
	}
	for _, marker := range state.Owned(vmName) {
		src := filepath.Join(profile, "state", marker)
		info, statErr := os.Stat(src)
		if errors.Is(statErr, os.ErrNotExist) || statErr == nil && info.IsDir() {
			continue
		}
		name := "markers/" + filepath.Base(marker)
		if err := writeArchiveFile(tw, name, src, digests); err != nil {
			diagnostics.Log("error", "hub", "导出实例标识失败："+err.Error())
			return
		}
	}
	_ = writeArchiveJSON(tw, "sha256.json", digests)
}

func writeArchiveJSON(tw *tar.Writer, name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: time.Now()}); err != nil {
		return err
	}
	_, err = tw.Write(data)
	return err
}

func writeArchiveFile(tw *tar.Writer, name, src string, digests map[string]string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return tw.WriteHeader(&tar.Header{Name: name, Linkname: target, Typeflag: tar.TypeSymlink, Mode: 0o777, ModTime: info.ModTime()})
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: int64(info.Mode().Perm()), Size: info.Size(), ModTime: info.ModTime()}); err != nil {
		return err
	}
	file, err := os.Open(src)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tw, hash), file); err != nil {
		return err
	}
	digests[name] = hex.EncodeToString(hash.Sum(nil))
	return nil
}

func walkArchiveTree(tw *tar.Writer, root, prefix string, digests map[string]string) error {
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(root, func(file string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		return writeArchiveFile(tw, path.Join(prefix, filepath.ToSlash(rel)), file, digests)
	})
}

func cleanArchivePath(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "\\:") || path.IsAbs(name) {
		return "", errors.New("实例包包含无效路径")
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return "", errors.New("实例包包含越界路径")
	}
	return clean, nil
}

func safeArchiveTarget(root, rel string) (string, error) {
	target := filepath.Join(root, filepath.FromSlash(rel))
	check, err := filepath.Rel(root, target)
	if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
		return "", errors.New("实例包包含越界路径")
	}
	for parent := target; parent != root && parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
		if info, err := os.Lstat(parent); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("实例包不能覆盖或穿过链接")
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return target, nil
}

func (s *Server) instanceImport(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	proxy := strings.TrimSpace(r.URL.Query().Get("proxy"))
	if name == "" || proxy == "" {
		requestError(w, errors.New("导入实例需要名称和代理"))
		return
	}
	tr := tar.NewReader(io.LimitReader(r.Body, 100<<30))
	header, err := tr.Next()
	if err != nil || header.Name != "format.json" || header.Typeflag != tar.TypeReg {
		requestError(w, errors.New("这不是有效的 Cage 实例包"))
		return
	}
	formatBytes, err := io.ReadAll(io.LimitReader(tr, 128<<10))
	if err != nil {
		requestError(w, err)
		return
	}
	var format instanceArchiveFormat
	if json.Unmarshal(formatBytes, &format) != nil || format.Format != instanceArchiveKind || format.Version != instanceArchiveVersion || format.VM == "" {
		requestError(w, errors.New("实例包版本不受支持"))
		return
	}
	inst, err := s.Instances.PrepareImport(name, proxy)
	if err != nil {
		requestError(w, err)
		return
	}
	cleanup := func(cause error) {
		if deleteErr := s.Instances.AbortImport(inst); deleteErr != nil {
			cause = errors.Join(cause, fmt.Errorf("清理未完成的导入实例失败：%w", deleteErr))
		}
		requestError(w, cause)
	}
	profile := s.Instances.Profile(inst)
	vmName := cage.InstanceName(profile, cage.EnvironmentDir(profile))
	home, err := cage.ProfileLimaHome(profile, false)
	if err != nil {
		cleanup(err)
		return
	}
	digests := map[string]string{}
	var checksums map[string]string
	var exportedConfig []byte
	var guestProfileStage string
	seen := map[string]bool{"format.json": true}
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			cleanup(err)
			return
		}
		name, err := cleanArchivePath(header.Name)
		if err != nil {
			cleanup(err)
			return
		}
		if seen[name] {
			cleanup(errors.New("实例包包含重复文件"))
			return
		}
		seen[name] = true
		if name == "sha256.json" {
			if header.Size > 4<<20 {
				cleanup(errors.New("实例包校验清单过大"))
				return
			}
			data, readErr := io.ReadAll(tr)
			if readErr != nil || json.Unmarshal(data, &checksums) != nil {
				cleanup(errors.New("实例包校验清单无效"))
				return
			}
			continue
		}
		var target string
		switch {
		case strings.HasPrefix(name, "profile/"):
			rel := strings.TrimPrefix(name, "profile/")
			if rel == guestprofile.Filename {
				if header.Typeflag != tar.TypeReg || header.Size > 8192 {
					cleanup(errors.New("实例包中的客机账户配置无效"))
					return
				}
				guestProfileStage, err = os.MkdirTemp(profile, ".import-guest-")
				if err != nil {
					cleanup(err)
					return
				}
				target = filepath.Join(guestProfileStage, guestprofile.Filename)
				break
			}
			if rel == "config.json" {
				if header.Size > 128<<10 {
					cleanup(errors.New("实例配置过大"))
					return
				}
				exportedConfig, err = io.ReadAll(tr)
				if err != nil {
					cleanup(err)
					return
				}
				digests[name] = archiveDigest(exportedConfig)
				continue
			}
			if !instanceExportFiles[rel] && !strings.HasPrefix(rel, "plugins/") {
				if _, err := io.Copy(io.Discard, tr); err != nil {
					cleanup(err)
					return
				}
				continue
			}
			target, err = safeArchiveTarget(profile, rel)
		case strings.HasPrefix(name, "vm/"):
			target, err = safeArchiveTarget(filepath.Join(home, vmName), strings.TrimPrefix(name, "vm/"))
		case strings.HasPrefix(name, "markers/"):
			base := path.Base(name)
			if strings.Contains(strings.TrimPrefix(name, "markers/"), "/") || !strings.HasSuffix(base, format.VM) {
				err = errors.New("实例包包含无效标识文件")
				break
			}
			marker := strings.TrimSuffix(base, format.VM) + vmName
			if !strings.HasPrefix(marker, ".agent-vm-") {
				err = errors.New("实例包包含未知标识文件")
				break
			}
			target, err = safeArchiveTarget(filepath.Join(profile, "state"), marker)
		default:
			err = errors.New("实例包包含未知内容")
		}
		if err != nil {
			cleanup(err)
			return
		}
		if header.Typeflag == tar.TypeSymlink {
			if !safeSymlink(header.Linkname) {
				cleanup(errors.New("实例包包含越界链接"))
				return
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				cleanup(err)
				return
			}
			if err := os.Symlink(header.Linkname, target); err != nil {
				cleanup(err)
				return
			}
			continue
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeRegA {
			cleanup(errors.New("实例包包含不支持的文件类型"))
			return
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			cleanup(err)
			return
		}
		hash, err := writeImportedFile(target, tr, os.FileMode(header.Mode)&0o700)
		if err != nil {
			cleanup(err)
			return
		}
		digests[name] = hash
	}
	if checksums == nil || !sameDigests(digests, checksums) {
		cleanup(errors.New("实例包校验失败，文件可能已损坏"))
		return
	}
	if guestProfileStage != "" {
		stagedProfile := filepath.Join(guestProfileStage, guestprofile.Filename)
		if err := host.ProtectFile(stagedProfile); err != nil {
			cleanup(err)
			return
		}
		importedProfile, err := guestprofile.Load(guestProfileStage)
		if err != nil || importedProfile == nil {
			cleanup(errors.Join(errors.New("实例包中的客机账户配置无效"), err))
			return
		}
		if err := guestprofile.Replace(profile, importedProfile); err != nil {
			cleanup(err)
			return
		}
		if err := os.Remove(stagedProfile); err != nil {
			cleanup(err)
			return
		}
		if err := os.Remove(guestProfileStage); err != nil {
			cleanup(err)
			return
		}
	}
	if len(exportedConfig) > 0 {
		if err := mergeImportedConfig(s.Instances.ConfigPath(inst), exportedConfig); err != nil {
			cleanup(err)
			return
		}
	}
	if err := s.Instances.CommitImport(r.Context(), inst, format.Group, format.Tags); err != nil {
		cleanup(err)
		return
	}
	imported, err := s.Instances.Resolve(inst.ID)
	if err != nil {
		cleanup(err)
		return
	}
	jsonReply(w, imported)
}

func archiveDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func writeImportedFile(target string, reader io.Reader, mode os.FileMode) (string, error) {
	if mode == 0 {
		mode = 0o600
	}
	file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(file, hash), reader)
	closeErr := file.Close()
	if copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = os.Remove(target)
		return "", copyErr
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func sameDigests(got, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for name, digest := range want {
		if got[name] != digest {
			return false
		}
	}
	return true
}

func safeSymlink(target string) bool {
	return target != "" && !strings.ContainsAny(target, "\\:") && !filepath.IsAbs(target) &&
		!strings.HasPrefix(target, "/") && !strings.Contains(target, "..")
}

func mergeImportedConfig(dest string, data []byte) error {
	var source cage.Config
	if json.Unmarshal(data, &source) != nil {
		return errors.New("实例包中的配置无效")
	}
	current, err := cage.Load(dest)
	if err != nil {
		return err
	}
	current.Timezone = source.Timezone
	current.Locale = source.Locale
	current.BrowserLanguage = source.BrowserLanguage
	current.DNSURL = source.DNSURL
	current.ExitPolicy = source.ExitPolicy
	if err := current.Validate(); err != nil {
		return fmt.Errorf("实例包中的配置无效：%w", err)
	}
	encoded, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return err
	}
	return managedproxy.Write(dest, append(encoded, '\n'))
}
