// detect.go 技术栈识别：按特征文件识别项目类型并给出默认值建议（功能设计 2.3）。
// 扫描根目录及最多 3 层子目录，跳过依赖/构建产物目录；命中多个全部返回，由用户选择。
package build

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Detection 一条识别结果。
type Detection struct {
	Type        string         `json:"type"`        // maven | gradle | npm | go | python
	Label       string         `json:"label"`       // 展示名
	Marker      string         `json:"marker"`      // 命中的特征文件名
	Dir         string         `json:"dir"`         // 相对 projectDir 的子目录（"." 表示根目录）
	Suggestions map[string]any `json:"suggestions"` // 建议的构建选项（键同 ConfigSchema）与附加提示
	Goal        string         `json:"goal,omitempty"`
	Artifact    string         `json:"artifact"` // 建议产物 glob
	Hint        string         `json:"hint,omitempty"`
}

const detectMaxDepth = 3

var detectSkipDirs = map[string]bool{
	"node_modules": true, ".git": true, ".svn": true, ".hg": true, "vendor": true,
	"target": true, "dist": true, "build": true, "out": true, ".idea": true, ".vscode": true,
	".gradle": true, "__pycache__": true, ".venv": true, ".dtk-venv": true, ".tox": true,
}

// Detect 识别 projectDir 下（含最多 3 层子目录）的构建类型；目录不存在返回 nil。
func Detect(projectDir string) []Detection {
	projectDir = strings.TrimSpace(projectDir)
	if projectDir == "" || !isDir(projectDir) {
		return nil
	}
	var out []Detection
	var walk func(dir, rel string, depth int)
	walk = func(dir, rel string, depth int) {
		out = append(out, detectInDir(dir, rel)...)
		if depth >= detectMaxDepth {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() || detectSkipDirs[e.Name()] {
				continue
			}
			subRel := e.Name()
			if rel != "." {
				subRel = rel + "/" + e.Name()
			}
			walk(filepath.Join(dir, e.Name()), subRel, depth+1)
		}
	}
	walk(projectDir, ".", 0)
	sortDetections(out)
	return out
}

func sortDetections(out []Detection) {
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := strings.Count(out[i].Dir, "/"), strings.Count(out[j].Dir, "/")
		if out[i].Dir == "." {
			di = -1
		}
		if out[j].Dir == "." {
			dj = -1
		}
		if di != dj {
			return di < dj
		}
		if out[i].Dir != out[j].Dir {
			return out[i].Dir < out[j].Dir
		}
		return out[i].Type < out[j].Type
	})
}

// detectInDir 识别单个目录（可同时命中多个类型）。
func detectInDir(dir, rel string) []Detection {
	var out []Detection
	// Maven
	if isFile(filepath.Join(dir, "pom.xml")) {
		out = append(out, Detection{
			Type: "maven", Label: "Maven", Marker: "pom.xml", Dir: rel,
			// clean install：install 已包含 package，并把模块装入本地仓库，适配多模块依赖。
			Goal: "clean install", Artifact: "target/*.jar", Suggestions: map[string]any{},
		})
	}
	// Gradle
	for _, marker := range []string{"build.gradle.kts", "build.gradle"} {
		if isFile(filepath.Join(dir, marker)) {
			hint := "build/libs/*.jar"
			sugg := map[string]any{}
			if isFile(filepath.Join(dir, "settings.gradle")) || isFile(filepath.Join(dir, "settings.gradle.kts")) {
				sugg["_note"] = "多模块项目（存在 settings.gradle），可用 :子项目:build 指定任务"
			}
			out = append(out, Detection{
				Type: "gradle", Label: "Gradle", Marker: marker, Dir: rel,
				Goal: "gradlew build", Artifact: hint, Suggestions: sugg,
			})
			break
		}
	}
	// NPM
	if isFile(filepath.Join(dir, "package.json")) {
		pm, locked := detectPM(dir)
		hint := ""
		if !isDir(filepath.Join(dir, "dist")) {
			hint = "未发现 dist 目录，产物 glob 请按项目实际修改"
		}
		out = append(out, Detection{
			Type: "npm", Label: "NPM", Marker: "package.json", Dir: rel,
			Goal: "install + run build", Artifact: "dist/**",
			Hint: hint,
			Suggestions: map[string]any{
				"pm":          pm,
				"install-cmd": "",
				"run":         "build",
			},
		})
		_ = locked
	}
	// Go
	if isFile(filepath.Join(dir, "go.mod")) {
		module, _ := goModInfo(dir)
		base := moduleBaseName(module)
		output := ""
		sugg := map[string]any{}
		if base != "" {
			output = "bin/" + base
			sugg["output"] = output
			sugg["_note"] = "读取 module " + module + "，建议输出 " + output
		}
		artifact := "bin/*"
		if output != "" {
			artifact = output
		}
		out = append(out, Detection{
			Type: "go", Label: "Go", Marker: "go.mod", Dir: rel,
			Goal: "go build", Artifact: artifact, Suggestions: sugg,
		})
	}
	// Python
	marker := ""
	switch {
	case isFile(filepath.Join(dir, "pyproject.toml")):
		marker = "pyproject.toml"
	case isFile(filepath.Join(dir, "requirements.txt")):
		marker = "requirements.txt"
	case isFile(filepath.Join(dir, "setup.py")):
		marker = "setup.py"
	}
	if marker != "" {
		sugg := map[string]any{}
		hasBS := pyprojectHasBuildSystem(dir)
		if marker == "pyproject.toml" && !hasBS {
			sugg["_note"] = "pyproject.toml 未声明 [build-system]，未配置 build-cmd 时将跳过构建"
		}
		out = append(out, Detection{
			Type: "python", Label: "Python", Marker: marker, Dir: rel,
			Goal: "install + build", Artifact: "dist/*", Suggestions: sugg,
		})
	}
	return out
}

// ApplyDetection 把一条识别结果应用到给定插件的表单态：
// 切换类型时先重置为新类型默认值，再覆盖有意义的建议项（跳过 _note 等提示键），返回提示文本。
func ApplyDetection(schema []Field, det Detection) (form map[string]any, note string) {
	form = FormFromOptions(schema, nil)
	for k, v := range det.Suggestions {
		if strings.HasPrefix(k, "_") {
			continue
		}
		// 仅覆盖 schema 中存在的字段
		found := false
		for _, f := range schema {
			if f.Key == k {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		// 用规范值经过 FormFromOptions 统一转成表单态
		converted := FormFromOptions(schema, map[string]any{k: v})
		form[k] = converted[k]
	}
	if n, ok := det.Suggestions["_note"].(string); ok {
		note = n
	}
	if det.Hint != "" {
		if note != "" {
			note += "；" + det.Hint
		} else {
			note = det.Hint
		}
	}
	return form, note
}
