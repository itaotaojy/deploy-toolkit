package ui

import (
	"path/filepath"
	"strings"
	"testing"

	"deploy-toolkit-go/internal/model"
)

// 打开 Maven 配置时，build_options 中的 JDK / language level 应回填到详情表单态，
// 旧式 1.8 写法归一为 8。
func TestDetailJavaOptionsLoad(t *testing.T) {
	app := newInteractionApp(t)
	cfg := model.DeployConfig{
		ID:           "cfg-java",
		Name:         "cmdb",
		BuildType:    "maven",
		ProjectDir:   t.TempDir(),
		BuildOptions: `{"jdk-home":"D:\\jdk8","language-level":"1.8"}`,
	}
	if err := app.store.UpsertConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	app.openDetail(cfg)

	if got := app.detail.javaJDK; got != `D:\jdk8` {
		t.Fatalf("javaJDK 回填错误：%q", got)
	}
	if got := app.detail.javaLang; got != "8" {
		t.Fatalf("javaLang 应归一为 8，实际 %q", got)
	}
}

// 手动切换到非 Java 技术栈时清空 Java 专属选择，避免残留选项被误展示。
func TestDetailJavaOptionsResetOnTypeSwitch(t *testing.T) {
	app := newInteractionApp(t)
	cfg := model.DeployConfig{ID: "cfg-java2", Name: "cmdb2", BuildType: "maven", ProjectDir: t.TempDir()}
	app.openDetail(cfg)
	app.detail.javaJDK = `D:\jdk17`
	app.detail.javaLang = "17"

	app.resetBuildOptsForType("go")
	if app.detail.javaJDK != "" || app.detail.javaLang != "" {
		t.Fatalf("切到 Go 后应清空 Java 选项：jdk=%q lang=%q", app.detail.javaJDK, app.detail.javaLang)
	}

	// Maven ↔ Gradle 互切保留 Java 选择（同属 Java 系）。
	app.detail.javaJDK = `D:\jdk21`
	app.detail.javaLang = "21"
	app.resetBuildOptsForType("gradle")
	if app.detail.javaJDK != `D:\jdk21` || app.detail.javaLang != "21" {
		t.Fatalf("Maven→Gradle 应保留 Java 选项：jdk=%q lang=%q", app.detail.javaJDK, app.detail.javaLang)
	}
}

// 设置页 JDK 列表从 settings.jdk_list 载入，空名称行不过滤（编辑中允许只填名称），
// 但持久化收集时会跳过没有路径的行。
func TestJDKListSettingsRoundTrip(t *testing.T) {
	app := newInteractionApp(t)
	if err := app.store.SetSetting("jdk_list", `[{"name":"JDK8","home":"D:\\jdk8"},{"name":"17","home":"D:\\jdk17"}]`); err != nil {
		t.Fatal(err)
	}
	app.loadSettingsForm()
	if len(app.setJDKs) != 2 {
		t.Fatalf("应载入 2 个 JDK，实际 %d", len(app.setJDKs))
	}
	if app.setJDKs[0].Name != "JDK8" || app.setJDKs[0].Home != `D:\jdk8` {
		t.Fatalf("第一行错误：%#v", app.setJDKs[0])
	}
	if app.setJDKs[0].ID == app.setJDKs[1].ID {
		t.Fatal("每行应有稳定且不同的渲染 ID")
	}

	// 新增一个只有名称、没有路径的行：收集 JSON 时应被跳过。
	app.setJDKs = append(app.setJDKs, jdkForm{ID: 99, Name: "空路径", Home: "  "})
	json := app.jdkListJSON()
	if !strings.Contains(json, "jdk8") || !strings.Contains(json, "jdk17") {
		t.Fatalf("有效 JDK 应被序列化：%s", json)
	}
	if strings.Contains(json, "空路径") {
		t.Fatalf("无路径行不应持久化：%s", json)
	}

	// 名称留空时用目录名兜底。
	app.setJDKs = []jdkForm{{ID: 1, Name: "  ", Home: filepath.Join("D:", "jdks", "jdk21")}}
	json = app.jdkListJSON()
	if !strings.Contains(json, "jdk21") {
		t.Fatalf("空名称应以目录名兜底：%s", json)
	}
}
