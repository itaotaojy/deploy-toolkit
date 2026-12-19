// Package artifact 产物发现：按 glob/目录定位构建产物。与构建后端解耦——所有插件共用。
// 对应 Rust 版 src/artifact.rs。
package artifact

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// skipDirs 遍历产物目录时跳过的版本控制/IDE/依赖目录，避免把缓存文件误当产物。
var skipDirs = map[string]bool{".git": true, ".idea": true, "node_modules": true, ".vscode": true}

// FindArtifact 按 glob 在项目目录下找最新产物。匹配链（逐级兜底）：
//  1. 精确 glob（相对项目目录或文件名）
//  2. **/ + glob：任意子目录递归匹配
//  3. 文件名兜底：取 glob 最后一段按文件名全树匹配，取最新并 WARN
//  4. 全部落空：报错并列出最近的同扩展名文件 + 建议 glob
func FindArtifact(projectDir, pattern string) (string, error) {
	files, err := collectFiles(projectDir)
	if err != nil {
		return "", err
	}

	relNorm := func(p string) string {
		rel, _ := filepath.Rel(projectDir, p)
		return strings.ReplaceAll(rel, "\\", "/")
	}

	mtime := func(p string) time.Time {
		info, err := os.Stat(p)
		if err != nil {
			return time.Time{}
		}
		return info.ModTime()
	}
	sortNewest := func(list []string) {
		sort.Slice(list, func(i, j int) bool { return mtime(list[j]).Before(mtime(list[i])) })
	}

	// pass 1：精确匹配（相对路径或文件名）
	m1, err := compileMatcher(pattern)
	if err != nil {
		return "", err
	}
	var matches []string
	for _, p := range files {
		name := filepath.Base(p)
		if m1.MatchString(relNorm(p)) || m1.MatchString(name) {
			matches = append(matches, p)
		}
	}
	if len(matches) > 0 {
		sortNewest(matches)
		return matches[0], nil
	}

	// pass 2：**/ 递归匹配（多模块项目）
	if !strings.HasPrefix(pattern, "**/") {
		if m2, err := compileMatcher("**/" + pattern); err == nil {
			for _, p := range files {
				if m2.MatchString(relNorm(p)) {
					matches = append(matches, p)
				}
			}
			if len(matches) > 0 {
				sortNewest(matches)
				best := matches[0]
				slog.Warn("[ARTIFACT] glob 未在项目根命中，递归匹配到（多模块项目）", "glob", pattern, "file", relNorm(best))
				return best, nil
			}
		}
	}

	// pass 3：文件名兜底
	fnamePart := lastSegment(pattern)
	if fm, err := compileMatcher(fnamePart); err == nil {
		var candidates []string
		for _, p := range files {
			if fm.MatchString(filepath.Base(p)) {
				candidates = append(candidates, p)
			}
		}
		sortNewest(candidates)
		if len(candidates) > 0 {
			best := candidates[0]
			rel := relNorm(best)
			parent := filepath.Dir(rel)
			suggest := fnamePart
			if parent != "." && parent != "" {
				suggest = strings.ReplaceAll(parent, "\\", "/") + "/" + fnamePart
			}
			slog.Warn("[ARTIFACT] glob 未命中，已按文件名兜底使用（最新）", "glob", pattern, "file", rel)
			slog.Warn("[ARTIFACT] 建议把产物 glob 改为", "suggest", suggest)
			return best, nil
		}
	}

	// 全部落空：诊断信息与建议
	ext := filepath.Ext(pattern)
	var recent []string
	for _, p := range files {
		if ext != "" && filepath.Ext(p) == ext {
			recent = append(recent, p)
		}
	}
	sortNewest(recent)
	var diag strings.Builder
	for _, p := range firstN(recent, 5) {
		age := "?"
		if info, err := os.Stat(p); err == nil {
			age = fmt.Sprintf("%d 分钟前", int(time.Since(info.ModTime()).Minutes()))
		}
		fmt.Fprintf(&diag, "  %s（%s）\n", relNorm(p), age)
	}
	slog.Error("未找到匹配产物", "glob", pattern, "dir", projectDir)
	diagText := diag.String()
	if diagText == "" {
		diagText = "项目中没有同类型文件，请确认构建已产出。\n"
	} else {
		diagText = "项目中最近的同类型文件：\n" + diagText
	}
	hint := filepath.Base(pattern)
	if hint == "" {
		hint = "*"
	}
	return "", fmt.Errorf("未找到匹配产物 glob=%q（项目目录: %s）。%s可直接把产物 glob 改成上述路径的目录部分 + %q",
		pattern, projectDir, diagText, hint)
}

// FindLatestJarIn 在目录（含子目录）里找最新的 *.jar / *.war —— 手动指定产物目录时使用。
func FindLatestJarIn(dir string) (string, error) {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("指定的产物目录不存在: %s", dir)
	}
	files, err := collectFiles(dir)
	if err != nil {
		return "", err
	}
	var jars []string
	for _, p := range files {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(p), "."))
		if ext == "jar" || ext == "war" {
			jars = append(jars, p)
		}
	}
	if len(jars) == 0 {
		return "", fmt.Errorf("指定的产物目录中没有 .jar/.war 文件: %s", dir)
	}
	sort.Slice(jars, func(i, j int) bool {
		mi, _ := os.Stat(jars[i])
		mj, _ := os.Stat(jars[j])
		if mi == nil || mj == nil {
			return false
		}
		return mj.ModTime().Before(mi.ModTime())
	})
	slog.Info("目录内最新产物", "file", jars[0])
	return jars[0], nil
}

// collectFiles 递归收集项目文件（跳过 .git/.idea/node_modules/.vscode）。
func collectFiles(dir string) ([]string, error) {
	var out []string
	var walk func(d string) error
	walk = func(d string) error {
		entries, err := os.ReadDir(d)
		if err != nil {
			return nil
		}
		for _, e := range entries {
			p := filepath.Join(d, e.Name())
			if e.IsDir() {
				if !skipDirs[e.Name()] {
					_ = walk(p)
				}
			} else {
				out = append(out, p)
			}
		}
		return nil
	}
	if err := walk(dir); err != nil {
		return nil, fmt.Errorf("读取目录失败: %s: %w", dir, err)
	}
	return out, nil
}

func compileMatcher(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	runes := []rune(pattern)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch c {
		case '*':
			if i+1 < len(runes) && runes[i+1] == '*' {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '.', '+', '(', ')', '[', ']', '{', '}', '^', '$', '|', '\\':
			b.WriteString("\\")
			b.WriteRune(c)
		default:
			b.WriteRune(c)
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, fmt.Errorf("产物 glob 非法 %q: %w", pattern, err)
	}
	return re, nil
}

func lastSegment(pattern string) string {
	norm := strings.ReplaceAll(pattern, "\\", "/")
	if i := strings.LastIndex(norm, "/"); i >= 0 {
		return norm[i+1:]
	}
	return pattern
}

func firstN(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
