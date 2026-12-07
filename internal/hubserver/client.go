package hubserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

// Running reports whether the service of root runs.
func Running(root string) bool { return workbench.LockHeld(filepath.Join(Dir(root), lockName)) }

func readRecord(root string) (Record, error) {
	var r Record
	b, err := os.ReadFile(filepath.Join(Dir(root), controlFile))
	if err != nil {
		return r, err
	}
	if json.Unmarshal(b, &r) != nil || r.Port < 1 || len(r.Token) != 64 {
		return r, errors.New("管理中心的连接记录无效")
	}
	return r, nil
}

func call(ctx context.Context, r Record, path string, body, reply any) (int, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	origin := fmt.Sprintf("http://localhost:%d", r.Port)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+path, bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 10 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if reply != nil && res.StatusCode == http.StatusOK {
		err = json.NewDecoder(res.Body).Decode(reply)
	}
	return res.StatusCode, err
}

// EntryURL starts the service of root when it is not running, and returns a
// one-time address that opens global management.
func EntryURL(ctx context.Context, root, exe string) (string, error) {
	if !Running(root) {
		if exe == "" {
			var err error
			if exe, err = os.Executable(); err != nil {
				return "", err
			}
		}
		err := workbench.StartDetached(func() *exec.Cmd {
			cmd := exec.Command(exe, "hub", "serve")
			cmd.Env = append(os.Environ(), "CLAUDE_CAGE_INSTANCES="+root)
			return cmd
		})
		if err != nil {
			return "", fmt.Errorf("无法启动管理中心：%w", err)
		}
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		r, err := readRecord(root)
		if err == nil {
			var reply struct {
				URL string `json:"url"`
			}
			status, callErr := call(ctx, r, "/api/launch", map[string]string{"token": r.Token}, &reply)
			if callErr == nil && status == http.StatusOK && reply.URL != "" {
				return reply.URL, nil
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return "", errors.New("管理中心没有就绪，请查看 hub/logs 中的日志")
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// Stop ends the service of root, if it runs. The shared proxy core keeps
// running: instances still use it.
func Stop(root string) error {
	// A record a crashed service left names a process id that may now belong
	// to another program: only signal it while the service holds its lock.
	if !Running(root) {
		return nil
	}
	r, err := readRecord(root)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	status, callErr := call(ctx, r, "/api/shutdown", map[string]string{"token": r.Token}, nil)
	if callErr != nil {
		return fmt.Errorf("无法请求管理中心正常退出：%w", callErr)
	}
	if status == http.StatusUnauthorized || status == http.StatusNotFound {
		// A pre-shutdown API build treated this path as an ordinary API. Keep
		// the established restart path once, so an existing user can upgrade.
		p, err := os.FindProcess(r.PID)
		if err != nil {
			return err
		}
		if err := p.Kill(); err != nil && Running(root) {
			return err
		}
	} else if status != http.StatusAccepted {
		return fmt.Errorf("管理中心未接受退出请求（HTTP %d）", status)
	}
	deadline := time.Now().Add(10 * time.Second)
	for Running(root) {
		if time.Now().After(deadline) {
			return errors.New("管理中心没有退出")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}
