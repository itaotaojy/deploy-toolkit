<#
.SYNOPSIS
  一键打包当前 Go 项目（MyGo）：go build -> 收集产物到 dist/ -> 压缩为发布包。

.USAGE
  双击 package.bat（无参数）：一键发布到 GitHub
    = 自动处理版本号 -> 构建 -> 打包 -> 提交 -> push -> tag -> GitHub Release。
  命令行：
    .\package.ps1              # 只做本地完整流程：构建 + 收集 + 打 zip（windows-x64）
    .\package.ps1 -SkipBuild   # 跳过构建，直接用 build/ 现有产物打包
    .\package.ps1 -NoZip       # 只整理 dist 目录，不打 zip
    .\package.ps1 -NoOpen      # 结束后不自动打开 dist 文件夹
    .\package.ps1 -DryRun      # 只打印计划动作，不实际执行
    .\package.ps1 -Publish -Bump auto   # 构建打包并发布到 GitHub（版本已打 tag 时自动升 patch）
    .\package.bat token        # 交互式修改并保存 GitHub Release Token（不构建不发布）

.NOTES
  加 -Publish 即一键完成：构建打包 -> 提交代码 -> push -> tag -> GitHub Release。
  -Bump auto|none|patch|minor|major：发布前调整 mygo.json 版本号。
    auto（package.bat 默认）：当前版本尚未打 tag 时沿用当前版本，已打过 tag 时自动升 patch 版本；
    none：保持 mygo.json 版本不变（重发同一版本请配合已有 tag/Release）；
    也可指定 patch / minor / major 强制升级。
  Token 读取顺序：$env:GITHUB_TOKEN -> $env:GH_TOKEN -> gh auth token -> ~/.github-release-token（首次提示保存）。

  Go 工具链查找顺序：$env:GOEXE -> $env:GOROOT\bin\go.exe -> D:\code_de\go\bin\go.exe -> PATH 中的 go。
  未显式设置的 GOPATH / GOPROXY / GOTOOLCHAIN 会给出本机默认值（D:\code\go、goproxy.cn）。
  版本号读取自 mygo.json，并通过 -ldflags "-X .../internal/updater.Version=v<版本>" 注入程序。
  产物命名与 internal/updater 的 PlatformArtifact()/PlatformAssetSuffix() 对应：
    可执行文件 deploy-toolkit-go.exe（GUI）与 dtk.exe（控制台 CLI），压缩包 deploy-toolkit-go-v<版本>-windows-x64.zip（zip 根目录直接放两个 exe）。
#>
[CmdletBinding()]
param(
  [switch]$SkipBuild,   # 跳过 go build，复用 build/ 现有产物
  [switch]$NoZip,       # 只整理 dist 目录，不生成压缩包
  [switch]$NoOpen,      # 结束后不自动打开 dist 文件夹
  [switch]$DryRun,      # 试运行：只打印计划动作
  [switch]$Publish,     # 完整发布：提交 + push + tag + GitHub Release
  [ValidateSet('auto', 'none', 'patch', 'minor', 'major')]
  [string]$Bump,        # 发布前版本号策略（仅 -Publish 生效；auto=已有 tag 时升 patch）
  [string]$Message,     # 自定义 commit message（默认 Release v<版本>）
  [switch]$NoCommit,    # 不提交源码改动
  [switch]$NoPush,      # 不 push 分支
  [switch]$NoTag,       # 不创建/推送 tag
  [switch]$NoRelease,   # 不创建 GitHub Release
  [switch]$Draft,       # GitHub Release 作为草稿
  [string]$Remote,      # 首次运行时设置 origin
  [string]$Repo,        # 覆盖 owner/name（默认从 origin 推导）
  [string]$Proxy,       # GitHub API 代理，如 http://127.0.0.1:7897
  [switch]$NoProxy,     # 强制直连 GitHub API
  [switch]$SetToken,    # 仅交互式修改并保存 GitHub Release Token（不构建不发布）
  [switch]$Help         # 显示中文帮助
)

$ErrorActionPreference = 'Stop'
$ProgressPreference    = 'SilentlyContinue'   # Compress-Archive 提速

# ---------------------------------------------------------------- helpers
function Info { param($m) Write-Host "[*] $m" -ForegroundColor Cyan }
function Ok   { param($m) Write-Host "[+] $m" -ForegroundColor Green }
function Warn { param($m) Write-Host "[!] $m" -ForegroundColor Yellow }
function Stop2 {
  param($m)
  Write-Host "[x] $m" -ForegroundColor Red
  exit 1
}
function Run-Git {
  param([Parameter(ValueFromRemainingArguments = $true)][string[]]$GitArgs, [switch]$Optional, [switch]$ReadOnly)
  if ($DryRun -and -not $ReadOnly) { Info "git $($GitArgs -join ' ')"; return $null }
  $eap = $ErrorActionPreference
  $ErrorActionPreference = 'Continue'   # git 进度写 stderr，不让其抛异常
  $out = & git @GitArgs 2>&1
  $ErrorActionPreference = $eap
  if ($LASTEXITCODE -ne 0) {
    if ($Optional) { return $null }
    Write-Host $out
    Stop2 "git $($GitArgs[0]) 失败 (exit $LASTEXITCODE)"
  }
  return ($out | Out-String).Trim()
}

# 判断版本号是否已存在本地或远程 tag（用于 -Bump auto 自动决定是否升版本）
function Test-TagExists {
  param([string]$Tag)
  if (-not (Test-Path -LiteralPath (Join-Path $PSScriptRoot '.git'))) { return $false }
  $local = Run-Git rev-parse -q --verify "refs/tags/$Tag" -Optional -ReadOnly
  if ($local) { return $true }
  $remote = Run-Git ls-remote --tags origin "refs/tags/$Tag" -Optional -ReadOnly
  return [bool]$remote
}

# 计算下一个语义化版本号（仅支持 X.Y.Z）
function Step-Version {
  param([string]$Current, [ValidateSet('patch', 'minor', 'major')][string]$Part)
  if ($Current -notmatch '^v?(\d+)\.(\d+)\.(\d+)$') {
    Stop2 "mygo.json 的版本号 '$Current' 不是 X.Y.Z 格式，无法自动升版本；请手动修改或使用 -Bump none"
  }
  $major = [int]$Matches[1]
  $minor = [int]$Matches[2]
  $patch = [int]$Matches[3]
  switch ($Part) {
    'major' { $major++; $minor = 0; $patch = 0 }
    'minor' { $minor++; $patch = 0 }
    'patch' { $patch++ }
  }
  return "$major.$minor.$patch"
}

# 定位 Go 工具链，并为未设置的 Go 环境变量补本机默认值
function Resolve-GoExe {
  if ($env:GOEXE -and (Test-Path -LiteralPath $env:GOEXE)) { return $env:GOEXE }
  if (-not $env:GOROOT -and (Test-Path -LiteralPath 'D:\code_de\go\bin\go.exe')) {
    $env:GOROOT = 'D:\code_de\go'
  }
  if ($env:GOROOT) {
    $cand = Join-Path $env:GOROOT 'bin\go.exe'
    if (Test-Path -LiteralPath $cand) { return $cand }
  }
  $cmd = Get-Command go -ErrorAction SilentlyContinue
  if ($cmd) {
    if ($cmd.Path) { return $cmd.Path }
    return $cmd.Definition
  }
  Stop2 '找不到 go 可执行文件：请设置 GOROOT / GOEXE，或将 go 加入 PATH'
}

$sw = [Diagnostics.Stopwatch]::StartNew()
Set-Location -Path $PSScriptRoot

# ---------------------------------------------------------------- 帮助（package.bat help）
if ($Help) {
  Write-Host @'
Deploy Toolkit 打包与一键发布脚本

用法：
  package.bat                         一键发布到 GitHub（自动版本 -> 构建 -> 打包 -> 提交 -> push -> tag -> Release）
  package.bat local [选项]            仅本地打包：构建 + 整理 dist + 生成 zip，不提交、不推送、不发布
  package.bat token                   修改并保存 GitHub Release Token（输入不显示，不构建、不发布）
  package.bat help                    显示本帮助

本地打包选项（与 package.bat local 搭配）：
  -SkipBuild        跳过构建，复用 build 目录现有 exe
  -NoZip            只整理 dist 目录，不生成 zip
  -NoOpen           结束后不自动打开 dist 文件夹
  -DryRun           只预览流程，不实际执行

发布选项：
  -Publish          启用发布流程（直接传参给 package.ps1 时需要显式加上）
  -Bump <策略>      发布前版本号策略：auto（默认，版本已打 tag 时自动升 patch）
                    | none（保持当前版本，重发时覆盖同名 Release 资产）
                    | patch | minor | major
  -Message <文本>   自定义 commit message（默认 Release v<版本>）
  -NoCommit         不提交源码改动
  -NoPush           不推送分支
  -NoTag            不创建、不推送 tag
  -NoRelease        不创建 GitHub Release
  -Draft            将 GitHub Release 创建为草稿
  -Remote <URL>     首次运行设置 origin 仓库地址
  -Repo <owner/name> 覆盖 GitHub 仓库（默认从 origin 推导）
  -Proxy <URL>      GitHub API 代理，例如 http://127.0.0.1:7897
  -NoProxy          强制直连 GitHub API

Token 读取顺序：
  GITHUB_TOKEN 环境变量 -> GH_TOKEN 环境变量 -> gh auth token -> ~/.github-release-token
  首次发布时按提示输入即可；之后可用 `package.bat token` 修改。

常用示例：
  package.bat                         直接一键发布当前版本（有 tag 则自动升 patch）
  package.bat local                   只打包，不发布到 GitHub
  package.bat local -SkipBuild -NoOpen
  package.bat -DryRun -Publish -Bump auto    预览发布流程
  package.bat -Publish -Bump patch           强制升级 patch 版本后发布
  package.bat -Publish -Bump none            重发当前版本并替换 Release 资产
  package.bat token                   修改已保存的 GitHub Token
'@ | Write-Host
  exit 0
}

$IsGitRepo = Test-Path -LiteralPath (Join-Path $PSScriptRoot '.git')
$TokenFilePath = Join-Path $env:USERPROFILE '.github-release-token'

# ---------------------------------------------------------------- 修改 GitHub Token（package.bat token）
if ($SetToken) {
  if ($env:GITHUB_TOKEN -or $env:GH_TOKEN) {
    Warn '当前终端已设置 GITHUB_TOKEN/GH_TOKEN，发布时会优先使用环境变量；这里保存的文件仅在未设置环境变量时生效。'
  }
  $newToken = $null
  if ([Console]::IsInputRedirected) {
    $newToken = [Console]::In.ReadLine()
  } else {
    $sec = Read-Host '请输入新的 GitHub token（输入不显示）' -AsSecureString
    $b = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
    try { $newToken = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($b) }
    finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($b) }
  }
  if ($newToken) { $newToken = $newToken.Trim() }
  if (-not $newToken) { Stop2 'Token 不能为空，未修改' }
  if ($newToken -match '\s') { Stop2 'Token 中不应包含空白字符，未修改' }
  [IO.File]::WriteAllText($TokenFilePath, $newToken, [Text.Encoding]::ASCII)
  $masked = if ($newToken.Length -gt 8) { $newToken.Substring(0, 4) + '...' + $newToken.Substring($newToken.Length - 4) } else { '****' }
  Ok "GitHub Token 已更新：$masked"
  Ok "保存位置：$TokenFilePath"
  exit 0
}

# ---------------------------------------------------------------- 0. 工具链与环境
$GoExe = Resolve-GoExe
if (-not $env:GOPATH -and (Test-Path -LiteralPath 'D:\code\go')) { $env:GOPATH = 'D:\code\go' }
if (-not $env:GOPROXY) { $env:GOPROXY = 'https://goproxy.cn,direct' }
if (-not $env:GOTOOLCHAIN) { $env:GOTOOLCHAIN = 'auto' }
# git 不在 PATH 时（go mod 拉取 VCS 依赖、-Publish 都需要）补上常见安装目录
if (-not (Get-Command git -ErrorAction SilentlyContinue) -and (Test-Path -LiteralPath 'C:\Program Files\Git\cmd\git.exe')) {
  $env:PATH = "C:\Program Files\Git\cmd;$env:PATH"
}
Info "Go: $GoExe"

# ---------------------------------------------------------------- 1. 版本与产物名
$metaPath = Join-Path $PSScriptRoot 'mygo.json'
if (-not (Test-Path -LiteralPath $metaPath)) { Stop2 '找不到 mygo.json，无法读取版本号' }
$meta = Get-Content -LiteralPath $metaPath -Raw | ConvertFrom-Json
$Version = [string]$meta.version
if (-not $Version) { Stop2 'mygo.json 里找不到 version 字段' }

# -Publish 时按 -Bump 策略处理版本号：
# auto 在当前版本已有 tag（本地或远程）时自动升 patch；否则沿用当前版本。
$BumpRequested = $Publish -and $Bump
if ($BumpRequested) {
  $bumpKind = $Bump
  if ($bumpKind -eq 'none') {
    $bumpKind = $null
  } elseif ($bumpKind -eq 'auto') {
    if (Test-TagExists "v$Version") {
      $bumpKind = 'patch'
      Info "版本 v$Version 已存在 tag，自动升级：patch"
    } else {
      $bumpKind = $null
      Info "版本 v$Version 尚未发布，沿用当前版本"
    }
  }
  if ($bumpKind) {
    $NewVersion = Step-Version -Current $Version -Part $bumpKind
    if ($DryRun) {
      Info "DryRun: 将把 mygo.json 版本 $Version -> $NewVersion（-Bump $bumpKind）"
    } else {
      $metaRaw = [IO.File]::ReadAllText($metaPath)
      $metaNew = [regex]::Replace($metaRaw, '("version"\s*:\s*")[^"]+(")', '${1}' + $NewVersion + '${2}')
      $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
      [IO.File]::WriteAllText($metaPath, $metaNew, $utf8NoBom)
      Ok "版本号已更新：v$Version -> v$NewVersion（mygo.json）"
    }
    $Version = $NewVersion
  }
}

# 与 internal/updater 的 PlatformArtifact / PlatformAssetSuffix 保持一致（Windows x64）
$Platform   = 'windows-x64'
$ExeName    = 'deploy-toolkit-go.exe'
$DtkExeName = 'dtk.exe'
$StageDir   = Join-Path $PSScriptRoot 'dist\deploy-toolkit-go'
$DistDir    = Join-Path $PSScriptRoot 'dist'
$ZipPath    = Join-Path $DistDir "deploy-toolkit-go-v$Version-$Platform.zip"
$ExePath    = Join-Path $PSScriptRoot "build\$ExeName"
$DtkExePath = Join-Path $PSScriptRoot "build\$DtkExeName"
Ok "Version: v$Version  目标: $Platform"

# ---------------------------------------------------------------- 2. 构建
if ($SkipBuild) {
  Warn '跳过构建 (-SkipBuild)，复用 build 目录现有产物'
} else {
  $ldPkg = 'deploy-toolkit-go/internal/updater'
  # -H windowsgui：链接为 Windows GUI 子系统，启动 exe 时不再弹出 CMD 控制台窗口。
  $guiLdflags = "-s -w -H windowsgui -X $ldPkg.Version=v$Version"
  $dtkLdflags = "-s -w -X $ldPkg.Version=v$Version"
  $builds = @(
    @{ Out = "build\$ExeName";    Args = @('build', '-trimpath', '-ldflags', $guiLdflags, '-o', "build\$ExeName", './cmd/toolkit') },
    @{ Out = "build\$DtkExeName"; Args = @('build', '-trimpath', '-ldflags', $dtkLdflags, '-o', "build\$DtkExeName", './cmd/dtk') }
  )
  if ($DryRun) {
    foreach ($b in $builds) { Info ("go " + ($b.Args -join ' ')) }
    Info 'DryRun: 跳过实际构建'
  } else {
    $oldCgo = $env:CGO_ENABLED
    $env:CGO_ENABLED = '0'   # 依赖均为纯 Go（modernc sqlite / purego），无需 C 工具链
    foreach ($b in $builds) {
      Info ("go " + ($b.Args -join ' '))
      $eap = $ErrorActionPreference
      $ErrorActionPreference = 'Continue'
      & $GoExe @($b.Args)
      $ec = $LASTEXITCODE
      $ErrorActionPreference = $eap
      if ($ec -ne 0) {
        $env:CGO_ENABLED = $oldCgo
        Stop2 "go build 失败 ($($b.Out), exit $ec)"
      }
    }
    $env:CGO_ENABLED = $oldCgo
    Ok '构建完成'
  }
}

if ($DryRun) {
  foreach ($p in @($ExePath, $DtkExePath)) {
    if (-not (Test-Path -LiteralPath $p)) { Warn "DryRun: $p 尚不存在（实际运行时会先构建）" }
  }
} else {
  foreach ($p in @($ExePath, $DtkExePath)) {
    if (-not (Test-Path -LiteralPath $p)) { Stop2 "找不到可执行文件：$p（去掉 -SkipBuild 跑一次即可）" }
  }
}

# ---------------------------------------------------------------- 3. 收集产物到 dist/
$copyFiles = @('README.md', 'README.en.md', 'LICENSE-APACHE', 'LICENSE-MIT')
$exampleFile = 'examples\deploy.yml'
if (-not $DryRun) {
  Remove-Item -LiteralPath $StageDir -Recurse -Force -ErrorAction SilentlyContinue
  New-Item -Path $StageDir -ItemType Directory -Force | Out-Null
  Copy-Item -LiteralPath $ExePath -Destination $StageDir
  Copy-Item -LiteralPath $DtkExePath -Destination $StageDir
  foreach ($f in $copyFiles) {
    $src = Join-Path $PSScriptRoot $f
    if (Test-Path -LiteralPath $src) { Copy-Item -LiteralPath $src -Destination $StageDir }
  }
  if (Test-Path -LiteralPath (Join-Path $PSScriptRoot $exampleFile)) {
    $exDir = Join-Path $StageDir 'examples'
    New-Item -Path $exDir -ItemType Directory -Force | Out-Null
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot $exampleFile) -Destination $exDir
  }
  Ok '产物已收集：dist\deploy-toolkit-go\'
} else {
  Info "DryRun: 将收集 $ExeName + $DtkExeName + $($copyFiles -join ', ') + $exampleFile（若存在）到 dist\deploy-toolkit-go\"
}

# ---------------------------------------------------------------- 4. 打压缩包
if ($NoZip) {
  Warn '跳过打压缩包 (-NoZip)'
} else {
  if ($DryRun) {
    Info "DryRun: 将生成 $ZipPath"
  } else {
    if (Test-Path -LiteralPath $ZipPath) { Remove-Item -LiteralPath $ZipPath -Force }
    Compress-Archive -Path (Join-Path $StageDir '*') -DestinationPath $ZipPath
    $mb = [math]::Round((Get-Item -LiteralPath $ZipPath).Length / 1MB, 2)
    Ok "打包完成：$ZipPath  ($mb MB)"
  }
}

# ---------------------------------------------------------------- 5. 发布（-Publish：提交 + push + tag + GitHub Release）
if ($Publish) {
  if ($NoZip) { Stop2 '-Publish 需要压缩包产物，不能同时使用 -NoZip' }

  # git 仓库 / remote
  if (-not $IsGitRepo) {
    if (-not $Remote) { Stop2 '当前不是 git 仓库，首次运行请加 -Remote https://github.com/<user>/<repo>.git' }
    Info 'git init ...'
    if (-not $DryRun) {
      Run-Git init -b master | Out-Null
      Run-Git remote add origin $Remote | Out-Null
      $IsGitRepo = $true
    }
  }
  $originUrl = $null
  if ($IsGitRepo) { $originUrl = Run-Git remote get-url origin -Optional -ReadOnly }
  if (-not $originUrl) {
    if (-not $Remote) { Stop2 '没有配置 origin，请加 -Remote 或先执行 git remote add origin' }
    Run-Git remote add origin $Remote | Out-Null
    $originUrl = $Remote
    Ok "origin 已设置：$originUrl"
  }
  if (-not $Repo) {
    if ($originUrl -match 'github\.com[:/]([^/]+/[^/]+?)(?:\.git)?/?$') { $Repo = $Matches[1] }
    else { Stop2 "无法从 origin 推导 GitHub 仓库，请用 -Repo owner/name" }
  }
  $TagName = "v$Version"
  $Branch = $null
  if ($IsGitRepo) { $Branch = Run-Git branch --show-current -Optional -ReadOnly }
  if (-not $Branch) { $Branch = 'master' }
  Info "GitHub 仓库：$Repo  分支：$Branch  Tag：$TagName"

  # 提交
  if ($NoCommit) {
    Warn '跳过提交 (-NoCommit)'
  } else {
    $dirty = $null
    if ($IsGitRepo) { $dirty = Run-Git status --porcelain -ReadOnly } elseif ($DryRun) { $dirty = 'dry-run' }
    if ($dirty) {
      $commitMsg = if ($Message) { $Message } else { "Release $TagName" }
      Info "提交源码改动：$commitMsg"
      Run-Git add -A | Out-Null
      Run-Git commit -m $commitMsg | Out-Null
      if ($DryRun) { Info "DryRun: 将提交：$commitMsg" } else { Ok "已提交：$commitMsg" }
    } else {
      Ok '源码无改动，跳过提交'
    }
  }

  # push
  if ($NoPush) {
    Warn '跳过 push (-NoPush)'
  } else {
    Info "推送分支 $Branch ..."
    Run-Git push -u origin $Branch | Out-Null
    if ($DryRun) { Info "DryRun: 将推送分支 $Branch" } else { Ok '分支已推送' }
  }

  # tag
  if ($NoTag) {
    Warn '跳过 tag (-NoTag)'
  } else {
    $tagExists = $null
    if ($IsGitRepo) { $tagExists = Run-Git rev-parse -q --verify "refs/tags/$TagName" -Optional -ReadOnly }
    if ($tagExists) {
      Warn "Tag $TagName 已存在，跳过创建/推送（重发请先删除本地与远程 tag）"
    } else {
      Run-Git tag $TagName | Out-Null
      Run-Git push origin $TagName | Out-Null
      if ($DryRun) { Info "DryRun: 将创建并推送 Tag $TagName" } else { Ok "Tag $TagName 已创建并推送" }
    }
  }

  # GitHub Release
  if ($NoRelease) {
    Warn '跳过 GitHub Release (-NoRelease)'
  } elseif ($DryRun) {
    Info "DryRun: 将创建 Release $TagName 并上传 $ZipPath 与 .sha256"
  } else {
    $token = $env:GITHUB_TOKEN
    if (-not $token) { $token = $env:GH_TOKEN }
    if (-not $token) {
      $ghCmd = Get-Command gh -ErrorAction SilentlyContinue
      if ($ghCmd) {
        $ghToken = (& $ghCmd "auth" "token" 2>$null | Out-String).Trim()
        if ($LASTEXITCODE -eq 0 -and $ghToken) { $token = $ghToken }
      }
    }
    if (-not $token -and (Test-Path -LiteralPath $TokenFilePath)) { $token = (Get-Content -LiteralPath $TokenFilePath -Raw).Trim() }
    if (-not $token -and [Environment]::UserInteractive) {
      Write-Host ''
      $sec = Read-Host '请输入有 repo 权限的 GitHub token（输入不显示）' -AsSecureString
      $b = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
      $token = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($b)
      [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($b)
      if ($token) {
        $token = $token.Trim()
        [IO.File]::WriteAllText($TokenFilePath, $token, [Text.Encoding]::ASCII)
        Ok "Token 已保存到 $TokenFilePath（下次免输入）"
      }
    }
    if (-not $token) { Stop2 '没有 GitHub token，Release 未创建。代码与 tag 已推送；设置 GITHUB_TOKEN 后可重跑并加 -NoCommit -NoPush -NoTag' }

    $rp = @{}
    if (-not $NoProxy) {
      if (-not $Proxy) { $Proxy = if ($env:HTTPS_PROXY) { $env:HTTPS_PROXY } else { $env:HTTP_PROXY } }
      if ($Proxy) { $rp = @{ Proxy = $Proxy }; Info "GitHub API 代理：$Proxy" }
    }
    $headers = @{
      Authorization          = "Bearer $token"
      Accept                 = 'application/vnd.github+json'
      'X-GitHub-Api-Version' = '2022-11-28'
      'User-Agent'           = 'deploy-toolkit-release-script'
    }
    $body = @{
      tag_name               = $TagName
      name                   = "deploy-toolkit-go $TagName"
      prerelease             = $false
      draft                  = [bool]$Draft
      generate_release_notes = $true
    } | ConvertTo-Json

    Info "创建 GitHub Release $TagName ..."
    $rel = $null
    try {
      $rel = Invoke-RestMethod -Method Post -Uri "https://api.github.com/repos/$Repo/releases" -Headers $headers -Body $body -ContentType 'application/json' -TimeoutSec 120 @rp
      Ok "Release 已创建：$($rel.html_url)"
    } catch {
      $code = 0
      try { $code = [int]$_.Exception.Response.StatusCode } catch {}
      if ($code -eq 422) {
        Warn "Release $TagName 已存在，复用"
        $rel = Invoke-RestMethod -Method Get -Uri "https://api.github.com/repos/$Repo/releases/tags/$TagName" -Headers $headers -TimeoutSec 120 @rp
      } else {
        Write-Host $_.Exception.Message
        Stop2 "创建 Release 失败 (HTTP $code)，请检查 token 权限或代理设置"
      }
    }

    $shaFile = "$ZipPath.sha256"
    $sha = (Get-FileHash -Algorithm SHA256 $ZipPath).Hash.ToLower()
    "$sha  $([IO.Path]::GetFileName($ZipPath))" | Set-Content -Encoding Ascii $shaFile
    $uploadHeaders = @{
      Authorization          = "Bearer $token"
      Accept                 = 'application/vnd.github+json'
      'X-GitHub-Api-Version' = '2022-11-28'
      'User-Agent'           = 'deploy-toolkit-release-script'
    }
    foreach ($file in @($ZipPath, $shaFile)) {
      $name = [IO.Path]::GetFileName($file)
      $enc = [Uri]::EscapeDataString($name)
      foreach ($asset in @($rel.assets)) {
        if ($asset.name -eq $name) {
          Invoke-RestMethod -Method Delete -Uri "https://api.github.com/repos/$Repo/releases/assets/$($asset.id)" -Headers $headers -TimeoutSec 120 @rp | Out-Null
          Warn "已删除同名旧资产：$name"
        }
      }
      $ctype = if ($name -like '*.zip') { 'application/zip' } else { 'text/plain' }
      Info "上传 $name ..."
      # 用字节数组作为 Body，兼容 Windows PowerShell 5.1 与 PowerShell 7
      $bytes = [IO.File]::ReadAllBytes($file)
      Invoke-RestMethod -Method Post -Uri "https://uploads.github.com/repos/$Repo/releases/$($rel.id)/assets?name=$enc" -Headers $uploadHeaders -Body $bytes -ContentType $ctype -TimeoutSec 300 @rp | Out-Null
      Ok "已上传：$name"
    }
    $script:ReleaseUrl = $rel.html_url
    Ok "发布页：$($rel.html_url)"
  }
}

# ---------------------------------------------------------------- 6. 收尾
$sw.Stop()
Ok ("总耗时 {0:mm\:ss}s" -f $sw.Elapsed)
Write-Host ''
Write-Host 'Summary:' -ForegroundColor White
Write-Host "  版本   : v$Version ($Platform)"
Write-Host "  目录   : $StageDir"
if (-not $NoZip -and -not $DryRun) { Write-Host "  压缩包 : $ZipPath" }
if ($Publish) {
  Write-Host "  发布   : $(if ($NoRelease) { '未创建 GitHub Release' } elseif ($DryRun) { 'DryRun（未实际发布）' } else { $script:ReleaseUrl })"
}

if (-not $NoOpen -and -not $DryRun -and $env:OS -eq 'Windows_NT') {
  Start-Process explorer.exe -ArgumentList $DistDir
}