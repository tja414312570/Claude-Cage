package apps

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// SDKModule is the import that gives a script the app() helper.
const SDKModule = "cage:app"

// Compile bundles an action's script with everything it imports from the app
// folder into one CommonJS program for the runner, with an inline source map
// so errors name the original file and line. Imports may not leave the
// folder; Node built-ins do not exist in the runner.
func Compile(dir, script string) (string, error) {
	if err := checkRelative(script); err != nil {
		return "", err
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	inside := func(p string) bool {
		rel, err := filepath.Rel(root, p)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
	}
	confine := api.Plugin{
		Name: "cage-app-folder",
		Setup: func(b api.PluginBuild) {
			b.OnResolve(api.OnResolveOptions{Filter: `^cage:`}, func(args api.OnResolveArgs) (api.OnResolveResult, error) {
				if args.Path != SDKModule {
					return api.OnResolveResult{}, fmt.Errorf("没有模块“%s”", args.Path)
				}
				return api.OnResolveResult{Path: args.Path, External: true}, nil
			})
			b.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: "file"}, func(args api.OnLoadArgs) (api.OnLoadResult, error) {
				if !inside(args.Path) {
					return api.OnLoadResult{}, fmt.Errorf("脚本只能引用应用目录内的文件：%s", args.Path)
				}
				return api.OnLoadResult{}, nil
			})
		},
	}
	res := api.Build(api.BuildOptions{
		EntryPoints:   []string{filepath.Join(root, filepath.FromSlash(script))},
		AbsWorkingDir: root,
		Bundle:        true,
		Write:         false,
		Format:        api.FormatCommonJS,
		Platform:      api.PlatformNeutral,
		MainFields:    []string{"module", "main"},
		Target:        api.ES2017,
		Sourcemap:     api.SourceMapInline,
		SourceRoot:    "",
		Charset:       api.CharsetUTF8,
		LogLevel:      api.LogLevelSilent,
		Plugins:       []api.Plugin{confine},
	})
	if len(res.Errors) > 0 {
		var lines []string
		for i, m := range res.Errors {
			if i == 5 {
				break
			}
			where := ""
			if m.Location != nil {
				where = fmt.Sprintf("%s:%d:%d: ", m.Location.File, m.Location.Line, m.Location.Column+1)
			}
			lines = append(lines, where+m.Text)
		}
		return "", fmt.Errorf("脚本编译失败：%s", strings.Join(lines, "；"))
	}
	if len(res.OutputFiles) != 1 {
		return "", errors.New("脚本编译没有产生输出")
	}
	return string(res.OutputFiles[0].Contents), nil
}
