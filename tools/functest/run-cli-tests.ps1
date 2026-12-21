# run-cli-tests.ps1 — deploy-toolkit-go 黑盒 CLI 功能测试（FT-1 / FT-2）
# 用法：pwsh -NoProfile -File tools/functest/run-cli-tests.ps1 [-WorkDir <目录>]
# 说明：所有测试只使用临时目录，不触碰真实数据目录，不执行需要管理员权限的操作。
param([string]$WorkDir = "")

$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
if ($WorkDir -eq "") { $WorkDir = Join-Path $env:TEMP ("dtk-cli-tests-" + (Get-Date -Format 'yyyyMMdd-HHmmss')) }
New-Item -ItemType Directory -Force -Path $WorkDir, (Join-Path $WorkDir 'bin') | Out-Null
$bin = Join-Path $WorkDir 'bin'
$dtk = Join-Path $bin 'dtk.exe'
$gui = Join-Path $bin 'deploy-toolkit-go.exe'
$ctrlc = Join-Path $bin 'ctrlc.exe'

$script:Results = [System.Collections.Generic.List[object]]::new()

function Invoke-Exe {
    param([string]$File, [string[]]$Arguments = @(), [int]$TimeoutMs = 60000)
    $psi = [System.Diagnostics.ProcessStartInfo]::new()
    $psi.FileName = $File
    foreach ($a in $Arguments) { $psi.ArgumentList.Add([string]$a) }
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.UseShellExecute = $false
    $psi.CreateNoWindow = $true
    $p = [System.Diagnostics.Process]::Start($psi)
    $so = $p.StandardOutput.ReadToEndAsync()
    $se = $p.StandardError.ReadToEndAsync()
    if (-not $p.WaitForExit($TimeoutMs)) {
        try { $p.Kill($true) } catch {}
        throw "命令超时: $File $($Arguments -join ' ')"
    }
    [pscustomobject]@{ Code = $p.ExitCode; Out = $so.GetAwaiter().GetResult(); Err = $se.GetAwaiter().GetResult() }
}

function Assert-True([bool]$Cond, [string]$Msg) { if (-not $Cond) { throw $Msg } }
function Assert-Contains([string]$Text, [string]$Sub) {
    if ($Text -notlike "*$Sub*") {
        $t = if ($Text.Length -gt 400) { $Text.Substring(0, 400) + '…' } else { $Text }
        throw "期望包含「$Sub」，实际输出：$t"
    }
}

function Run-Case([string]$Id, [string]$Name, [scriptblock]$Body) {
    try {
        & $Body
        $script:Results.Add([pscustomobject]@{ Id = $Id; Name = $Name; Status = 'PASS'; Detail = '' })
        Write-Host "[PASS] $Id $Name"
    } catch {
        $d = $_.Exception.Message
        $script:Results.Add([pscustomobject]@{ Id = $Id; Name = $Name; Status = 'FAIL'; Detail = $d })
        Write-Host "[FAIL] $Id $Name :: $d"
    }
}

function New-Fixtures {
    $fx = Join-Path $WorkDir 'fixtures'
    if (Test-Path $fx) { Remove-Item -Recurse -Force $fx }
    $dirs = @(
        'maven', 'gradle', 'npm-pnpm', 'npm-yarn', 'npm-plain', 'go', 'python', 'python-bs', 'python-req',
        'empty', 'multi/sub/a/go', 'multi/sub/a/go/deep', 'multi/node_modules/pkg', 'multi/dist/pkg', 'multi/target/pkg'
    )
    foreach ($d in $dirs) { New-Item -ItemType Directory -Force -Path (Join-Path $fx $d) | Out-Null }
    Set-Content -Path (Join-Path $fx 'maven/pom.xml') -Value '<project><modelVersion>4.0.0</modelVersion><artifactId>demo</artifactId></project>'
    Set-Content -Path (Join-Path $fx 'gradle/build.gradle') -Value "plugins { id 'java' }"
    Set-Content -Path (Join-Path $fx 'gradle/settings.gradle') -Value "rootProject.name = 'demo'`ninclude('api')"
    Set-Content -Path (Join-Path $fx 'npm-pnpm/package.json') -Value '{ "name": "demo", "scripts": { "build": "echo build" } }'
    Set-Content -Path (Join-Path $fx 'npm-pnpm/pnpm-lock.yaml') -Value "lockfileVersion: '9.0'"
    Set-Content -Path (Join-Path $fx 'npm-yarn/package.json') -Value '{ "name": "demo", "scripts": { "build": "echo build" } }'
    Set-Content -Path (Join-Path $fx 'npm-yarn/yarn.lock') -Value "# yarn lockfile v1"
    Set-Content -Path (Join-Path $fx 'npm-plain/package.json') -Value '{ "name": "demo", "scripts": { "build": "echo build" } }'
    Set-Content -Path (Join-Path $fx 'go/go.mod') -Value "module example.com/demo/app`n`ngo 1.21`n"
    Set-Content -Path (Join-Path $fx 'go/main.go') -Value "package main`nfunc main() {}"
    Set-Content -Path (Join-Path $fx 'python/pyproject.toml') -Value "[project]`nname = 'demo'"
    Set-Content -Path (Join-Path $fx 'python/requirements.txt') -Value "requests==2.0"
    Set-Content -Path (Join-Path $fx 'python-bs/pyproject.toml') -Value "[build-system]`nrequires = ['setuptools']"
    Set-Content -Path (Join-Path $fx 'python-req/requirements.txt') -Value "flask"
    # multi：根 maven + sub/a/npm + sub/a/go/go.mod（深度 3）+ deep/python（深度 4，应忽略）+ 跳过目录
    Set-Content -Path (Join-Path $fx 'multi/pom.xml') -Value '<project><artifactId>root</artifactId></project>'
    Set-Content -Path (Join-Path $fx 'multi/sub/a/package.json') -Value '{ "name": "sub" }'
    Set-Content -Path (Join-Path $fx 'multi/sub/a/go/go.mod') -Value "module example.com/sub`n`ngo 1.21`n"
    Set-Content -Path (Join-Path $fx 'multi/sub/a/go/deep/requirements.txt') -Value "requests"
    Set-Content -Path (Join-Path $fx 'multi/node_modules/pkg/package.json') -Value '{ "name": "dep" }'
    Set-Content -Path (Join-Path $fx 'multi/dist/pkg/package.json') -Value '{ "name": "distpkg" }'
    Set-Content -Path (Join-Path $fx 'multi/target/pkg/package.json') -Value '{ "name": "targetpkg" }'
    return $fx
}

Write-Host "工作目录: $WorkDir"

# ---------- 构建产物 ----------
Run-Case 'FT-1-03' '构建 ctrlc / dtk / GUI 可执行文件' {
    Push-Location $repo
    $buildErrs = @()
    try {
        & go build -o $ctrlc ./tools/functest/ctrlc 2>&1 | Out-Host
        if ($LASTEXITCODE -ne 0) { $buildErrs += "go build ./tools/functest/ctrlc 失败 exit=$LASTEXITCODE" }
        & go build -o $dtk ./cmd/dtk 2>&1 | Out-Host
        if ($LASTEXITCODE -ne 0) { $buildErrs += "go build ./cmd/dtk 失败 exit=$LASTEXITCODE" }
        & go build -o $gui ./cmd/toolkit 2>&1 | Out-Host
        if ($LASTEXITCODE -ne 0) { $buildErrs += "go build ./cmd/toolkit 失败 exit=$LASTEXITCODE" }
        Assert-True (Test-Path $ctrlc) 'ctrlc.exe 未生成'
        Assert-True ((Test-Path $dtk) -and (Get-Item $dtk).Length -gt 1MB) 'dtk.exe 未生成或大小异常'
        if ($buildErrs.Count -gt 0) { throw ($buildErrs -join '；') }
        Assert-True ((Get-Item $gui).Length -gt 1MB) 'deploy-toolkit-go.exe 大小异常'
    } finally { Pop-Location }
}

$fx = New-Fixtures

# ---------- FT-2 CLI ----------
Run-Case 'FT-2-01' 'dtk --help / help 输出用法并退出 0' {
    $r = Invoke-Exe $dtk @('--help')
    Assert-True ($r.Code -eq 0) "exit=$($r.Code)"
    Assert-Contains $r.Out 'service install'
    Assert-Contains $r.Out 'run [--data-dir D]'
    $r2 = Invoke-Exe $dtk @('help')
    Assert-True ($r2.Code -eq 0) "help exit=$($r2.Code)"
}

Run-Case 'FT-2-02' '用法错误统一返回退出码 2' {
    $r = Invoke-Exe $dtk @()
    Assert-True ($r.Code -eq 2) "无参数 exit=$($r.Code)"
    Assert-Contains $r.Err '用法：dtk'
    $r = Invoke-Exe $dtk @('nope')
    Assert-True ($r.Code -eq 2) "未知命令 exit=$($r.Code)"
    Assert-Contains $r.Err '未知命令：nope'
    $r = Invoke-Exe $dtk @('service')
    Assert-True ($r.Code -eq 2) "service 无子命令 exit=$($r.Code)"
    $r = Invoke-Exe $dtk @('service', 'nope')
    Assert-True ($r.Code -eq 2) "未知 service 子命令 exit=$($r.Code)"
    Assert-Contains $r.Err '未知 service 子命令：nope'
}

function Get-Detect([string]$dir) {
    $r = Invoke-Exe $dtk @('build', 'detect', '--dir', $dir)
    Assert-True ($r.Code -eq 0) "detect $dir exit=$($r.Code) err=$($r.Err)"
    return @($r.Out | ConvertFrom-Json)
}

Run-Case 'FT-2-03' 'build detect 识别 Maven 项目' {
    $list = Get-Detect (Join-Path $fx 'maven')
    Assert-True ($list.Count -eq 1) "结果数量=$($list.Count)"
    $m = $list[0]
    Assert-True ($m.type -eq 'maven') "type=$($m.type)"
    Assert-True ($m.label -eq 'Maven') "label=$($m.label)"
    Assert-True ($m.marker -eq 'pom.xml') "marker=$($m.marker)"
    Assert-True ($m.dir -eq '.') "dir=$($m.dir)"
    Assert-True ($m.goal -eq 'clean package') "goal=$($m.goal)"
    Assert-True ($m.artifact -eq 'target/*.jar') "artifact=$($m.artifact)"
}

Run-Case 'FT-2-04' 'build detect 识别 Gradle 项目（含多模块提示）' {
    $list = Get-Detect (Join-Path $fx 'gradle')
    Assert-True ($list.Count -eq 1) "结果数量=$($list.Count)"
    $g = $list[0]
    Assert-True ($g.type -eq 'gradle') "type=$($g.type)"
    Assert-True ($g.marker -eq 'build.gradle') "marker=$($g.marker)"
    Assert-True ($g.goal -eq 'gradlew build') "goal=$($g.goal)"
    Assert-True ($g.artifact -eq 'build/libs/*.jar') "artifact=$($g.artifact)"
    Assert-Contains ([string]$g.suggestions._note) '多模块项目'
}

Run-Case 'FT-2-05' 'build detect 识别 NPM 项目并按锁文件推断包管理器' {
    $cases = @(@('npm-pnpm', 'pnpm'), @('npm-yarn', 'yarn'), @('npm-plain', 'npm'))
    foreach ($c in $cases) {
        $list = Get-Detect (Join-Path $fx $c[0])
        Assert-True ($list.Count -eq 1) "$($c[0]) 结果数量=$($list.Count)"
        $n = $list[0]
        Assert-True ($n.type -eq 'npm') "$($c[0]) type=$($n.type)"
        Assert-True ($n.suggestions.pm -eq $c[1]) "$($c[0]) pm=$($n.suggestions.pm) 期望=$($c[1])"
        Assert-True ($n.suggestions.run -eq 'build') "$($c[0]) run=$($n.suggestions.run)"
        Assert-True ($n.artifact -eq 'dist/**') "$($c[0]) artifact=$($n.artifact)"
        if ($c[0] -eq 'npm-plain') { Assert-Contains ([string]$n.hint) '未发现 dist 目录' }
    }
}

Run-Case 'FT-2-06' 'build detect 识别 Go 项目并给出输出建议' {
    $list = Get-Detect (Join-Path $fx 'go')
    Assert-True ($list.Count -eq 1) "结果数量=$($list.Count)"
    $g = $list[0]
    Assert-True ($g.type -eq 'go') "type=$($g.type)"
    Assert-True ($g.goal -eq 'go build') "goal=$($g.goal)"
    Assert-True ($g.suggestions.output -eq 'bin/app') "output=$($g.suggestions.output)"
    Assert-True ($g.artifact -eq 'bin/app') "artifact=$($g.artifact)"
    Assert-Contains ([string]$g.suggestions._note) 'example.com/demo/app'
}

Run-Case 'FT-2-07' 'build detect 识别 Python 项目（pyproject 优先）' {
    $list = Get-Detect (Join-Path $fx 'python')
    Assert-True ($list.Count -eq 1) "结果数量=$($list.Count)"
    $p = $list[0]
    Assert-True ($p.type -eq 'python') "type=$($p.type)"
    Assert-True ($p.marker -eq 'pyproject.toml') "marker=$($p.marker)"
    Assert-True ($p.artifact -eq 'dist/*') "artifact=$($p.artifact)"
    Assert-Contains ([string]$p.suggestions._note) '[build-system]'
    $list2 = Get-Detect (Join-Path $fx 'python-bs')
    Assert-True ($list2.Count -eq 1 -and $null -eq $list2[0].suggestions._note) '有 [build-system] 时不应出现跳过构建提示'
    $list3 = Get-Detect (Join-Path $fx 'python-req')
    Assert-True ($list3[0].marker -eq 'requirements.txt') "marker=$($list3[0].marker)"
}

Run-Case 'FT-2-08' 'build detect 多候选、深度限制、跳过目录与边界输入' {
    $list = Get-Detect (Join-Path $fx 'multi')
    $summary = ($list | ForEach-Object { "$($_.type)@$($_.dir)" }) -join ', '
    Assert-True ($list.Count -eq 3) "multi 结果数量=$($list.Count)（$summary）"
    Assert-True ($list[0].type -eq 'maven' -and $list[0].dir -eq '.') "首项应为根 maven，实际=$summary"
    Assert-True (@($list | Where-Object { $_.type -eq 'npm' -and $_.dir -eq 'sub/a' }).Count -eq 1) "缺少 npm@sub/a（$summary）"
    Assert-True (@($list | Where-Object { $_.type -eq 'go' -and $_.dir -eq 'sub/a/go' }).Count -eq 1) "缺少 go@sub/a/go（$summary）"
    Assert-True (@($list | Where-Object { $_.dir -like '*node_modules*' -or $_.dir -like '*dist*' -or $_.dir -like '*target*' }).Count -eq 0) "不应扫描跳过目录（$summary）"
    Assert-True (@($list | Where-Object { $_.dir -like '*deep*' }).Count -eq 0) "不应扫描第 4 层目录（$summary）"
    # 不存在目录与空目录
    $r = Invoke-Exe $dtk @('build', 'detect', '--dir', (Join-Path $fx 'no-such-dir'))
    Assert-True ($r.Code -eq 0) "不存在目录 exit=$($r.Code)"
    Assert-True ((@($r.Out | ConvertFrom-Json)).Count -eq 0) "不存在目录应输出空数组：$($r.Out)"
    $r = Invoke-Exe $dtk @('build', 'detect', '--dir', (Join-Path $fx 'empty'))
    Assert-True ($r.Code -eq 0) "空目录 exit=$($r.Code)"
    Assert-True ((@($r.Out | ConvertFrom-Json)).Count -eq 0) "空目录应输出空数组：$($r.Out)"
}

Run-Case 'FT-2-09' 'build detect 非法参数返回退出码 2' {
    $r = Invoke-Exe $dtk @('build', 'detect', '--bad')
    Assert-True ($r.Code -eq 2) "未知参数 exit=$($r.Code)"
    Assert-Contains $r.Err '未知参数：--bad'
    $r = Invoke-Exe $dtk @('build', 'detect', '--dir')
    Assert-True ($r.Code -eq 2) "--dir 缺值 exit=$($r.Code)"
}

Run-Case 'FT-2-10' 'service status 文本与 JSON 输出' {
    $r = Invoke-Exe $dtk @('service', 'status')
    Assert-True ($r.Code -eq 0) "status exit=$($r.Code)"
    Assert-Contains $r.Out '服务：DeployToolkit'
    Assert-Contains $r.Out '启动类型：'
    $rj = Invoke-Exe $dtk @('service', 'status', '--json')
    Assert-True ($rj.Code -eq 0) "status --json exit=$($rj.Code)"
    $j = $rj.Out | ConvertFrom-Json
    Assert-True ($j.service -eq 'DeployToolkit') "service=$($j.service)"
    Assert-True ($j.state -eq 'not_installed') "state=$($j.state)（期望测试机未安装服务）"
    foreach ($f in @('state', 'start_type', 'account', 'pid', 'version', 'data_dir', 'ready', 'started_at')) {
        Assert-True ($null -ne $j.PSObject.Properties[$f]) "JSON 缺少字段 $f"
    }
    Assert-True ($j.data_dir -like '*ProgramData\DeployToolkit') "默认数据目录=$($j.data_dir)"
    Assert-True ($j.ready -eq $false) "ready=$($j.ready)"
}

Run-Case 'FT-2-11' 'service logs 读取末尾日志与缺失日志错误' {
    $empty = Join-Path $WorkDir 'logs-empty'
    New-Item -ItemType Directory -Force -Path $empty | Out-Null
    $r = Invoke-Exe $dtk @('service', 'logs', '--tail', '5', '--data-dir', $empty)
    Assert-True ($r.Code -eq 1) "空目录 exit=$($r.Code)"
    Assert-Contains $r.Err '读取日志失败'
    $ld = Join-Path $WorkDir 'logs-tail'
    New-Item -ItemType Directory -Force -Path (Join-Path $ld 'logs') | Out-Null
    $lines = 1..8 | ForEach-Object { "line-$_" }
    Set-Content -Path (Join-Path $ld 'logs/dtk.log') -Value $lines
    $r2 = Invoke-Exe $dtk @('service', 'logs', '--tail', '3', '--data-dir', $ld)
    Assert-True ($r2.Code -eq 0) "有日志 exit=$($r2.Code) err=$($r2.Err)"
    $outLines = @($r2.Out -split "`r?`n" | Where-Object { $_ -ne '' })
    Assert-True ($outLines.Count -eq 3) "应输出 3 行，实际 $($outLines.Count)：$($r2.Out)"
    Assert-True ($outLines[0] -eq 'line-6' -and $outLines[2] -eq 'line-8') "末尾行不正确：$($outLines -join ',')"
}

Run-Case 'FT-2-12' '非管理员执行服务管理命令返回 5 且无系统改动' {
    $svcBefore = Get-Service -Name DeployToolkit -ErrorAction SilentlyContinue
    Assert-True ($null -eq $svcBefore) '测试机当前不应存在 DeployToolkit 服务'
    $programData = Join-Path $env:ProgramData 'DeployToolkit'
    $pdBefore = Test-Path $programData
    $cmds = @(
        @('service', 'install'),
        @('service', 'uninstall'),
        @('service', 'uninstall', '--purge', '--yes'),
        @('service', 'start'),
        @('service', 'stop'),
        @('service', 'restart'),
        @('service', 'set-start', 'auto')
    )
    foreach ($c in $cmds) {
        $r = Invoke-Exe $dtk $c
        Assert-True ($r.Code -eq 5) "$($c -join ' ') exit=$($r.Code)（期望 5）err=$($r.Err)"
        Assert-True ($r.Err -like '*管理员*') "$($c -join ' ') stderr 应提示管理员权限：$($r.Err)"
    }
    Assert-True ($null -eq (Get-Service -Name DeployToolkit -ErrorAction SilentlyContinue)) '服务不应被创建'
    Assert-True ($pdBefore -eq (Test-Path $programData)) 'ProgramData 目录不应被创建'
}

Run-Case 'FT-2-13' '参数校验与升级 helper' {
    $r = Invoke-Exe $dtk @('service', 'set-start')
    Assert-True ($r.Code -eq 2) "set-start 无参数 exit=$($r.Code)"
    Assert-Contains $r.Err '用法：dtk service set-start'
    $r = Invoke-Exe $dtk @('service', 'apply-pending')
    Assert-True ($r.Code -eq 2) "apply-pending 缺 --data-dir exit=$($r.Code)"
    Assert-Contains $r.Err '缺少 --data-dir'
    $empty = Join-Path $WorkDir 'pending-empty'
    $r = Invoke-Exe $dtk @('service', 'apply-pending', '--data-dir', $empty)
    Assert-True ($r.Code -eq 0) "无 pending 更新 exit=$($r.Code) err=$($r.Err)"
    Assert-Contains $r.Out '没有待应用的更新'
    # uninstall --purge 缺少 --yes 的校验位于管理员检查之后（非管理员先得到 5）
    $r = Invoke-Exe $dtk @('service', 'uninstall', '--purge')
    Assert-True ($r.Code -eq 5) "非管理员 uninstall --purge exit=$($r.Code)"
}

# ---------- FT-1 无头模式 ----------
Run-Case 'FT-1-04' 'dtk run 数据目录初始化' {
    $dd = Join-Path $WorkDir 'run-init'
    if (Test-Path $dd) { Remove-Item -Recurse -Force $dd }
    $outF = Join-Path $WorkDir 'run-init.out'; $errF = Join-Path $WorkDir 'run-init.err'
    $p = Start-Process -FilePath $dtk -ArgumentList @('run', '--data-dir', $dd) -PassThru -WindowStyle Hidden -RedirectStandardOutput $outF -RedirectStandardError $errF
    try {
        $readyPath = Join-Path $dd 'service.ready'
        $deadline = (Get-Date).AddSeconds(10)
        while (-not (Test-Path $readyPath) -and (Get-Date) -lt $deadline -and -not $p.HasExited) { Start-Sleep -Milliseconds 200 }
        Assert-True (-not $p.HasExited) "dtk run 提前退出 code=$($p.ExitCode) err=$(Get-Content $errF -Raw -ErrorAction SilentlyContinue)"
        Assert-True (Test-Path $readyPath) '未生成 service.ready'
        Assert-True (Test-Path (Join-Path $dd '.master.key')) '未生成 .master.key'
        Assert-True ((Get-Item (Join-Path $dd '.master.key')).Length -eq 32) '.master.key 长度应为 32 字节'
        Assert-True (Test-Path (Join-Path $dd 'deploy-toolkit-rs.db')) '未生成 SQLite 数据库'
        Assert-True (Test-Path (Join-Path $dd 'logs/dtk.log')) '未生成 logs/dtk.log'
        Assert-True (Test-Path (Join-Path $dd 'logs/runs')) '未生成 logs/runs 目录'
        Assert-True (Test-Path (Join-Path $dd 'instance.lock')) '未生成 instance.lock'
        $lock = Get-Content (Join-Path $dd 'instance.lock') -Raw | ConvertFrom-Json
        Assert-True ($lock.pid -eq $p.Id) "lock.pid=$($lock.pid) 进程=$($p.Id)"
        Assert-True ($lock.owner -eq 'service') "lock.owner=$($lock.owner)"
        $ready = Get-Content $readyPath -Raw | ConvertFrom-Json
        Assert-True ($ready.pid -eq $p.Id) "ready.pid=$($ready.pid) 进程=$($p.Id)"
        Assert-True ([string]$ready.version -ne '') 'ready.version 为空'
        Assert-True ([string]$ready.started_at -match '^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$') "ready.started_at=$($ready.started_at)"
        Assert-True ($ready.data_dir -eq $dd) "ready.data_dir=$($ready.data_dir)"
        Start-Sleep -Milliseconds 500
        $outText = Get-Content $outF -Raw -ErrorAction SilentlyContinue
        Assert-Contains $outText '无头模式运行中'
    } finally {
        if (-not $p.HasExited) { try { $p.Kill() } catch {}; $p.WaitForExit(5000) | Out-Null }
    }
}

Run-Case 'FT-1-05' '同一数据目录第二实例被拒绝（退出码 1，提示占用 PID）' {
    $dd = Join-Path $WorkDir 'run-busy'
    if (Test-Path $dd) { Remove-Item -Recurse -Force $dd }
    $p1 = Start-Process -FilePath $dtk -ArgumentList @('run', '--data-dir', $dd) -PassThru -WindowStyle Hidden -RedirectStandardOutput (Join-Path $WorkDir 'busy1.out') -RedirectStandardError (Join-Path $WorkDir 'busy1.err')
    try {
        $deadline = (Get-Date).AddSeconds(10)
        while (-not (Test-Path (Join-Path $dd 'service.ready')) -and (Get-Date) -lt $deadline) { Start-Sleep -Milliseconds 200 }
        Assert-True (Test-Path (Join-Path $dd 'service.ready')) '第一个实例未就绪'
        $r = Invoke-Exe $dtk @('run', '--data-dir', $dd) 20000
        Assert-True ($r.Code -eq 1) "第二实例 exit=$($r.Code)"
        Assert-Contains $r.Err '启动失败'
        Assert-Contains $r.Err '正被后台服务使用'
        Assert-Contains $r.Err "PID $($p1.Id)"
        Assert-True (-not $p1.HasExited) '第一个实例不应被第二实例影响'
    } finally {
        if (-not $p1.HasExited) { try { $p1.Kill() } catch {}; $p1.WaitForExit(5000) | Out-Null }
    }
}

Run-Case 'FT-1-06' 'Ctrl+C 优雅停机：退出码 0、移除 ready/lock、日志记录停机' {
    $dd = Join-Path $WorkDir 'run-graceful'
    if (Test-Path $dd) { Remove-Item -Recurse -Force $dd }
    $r = Invoke-Exe $ctrlc @('--', $dtk, 'run', '--data-dir', $dd) 40000
    Assert-True ($r.Code -eq 0) "ctrlc helper exit=$($r.Code) err=$($r.Err)"
    Assert-Contains $r.Out 'CTRL_C_SENT=true'
    Assert-Contains $r.Out 'TIMED_OUT=false'
    Assert-Contains $r.Out 'EXIT_CODE=0'
    Assert-Contains $r.Out '已停止'
    Assert-True (-not (Test-Path (Join-Path $dd 'service.ready'))) 'service.ready 未移除'
    Assert-True (-not (Test-Path (Join-Path $dd 'instance.lock'))) 'instance.lock 未移除'
    $log = Get-Content (Join-Path $dd 'logs/dtk.log') -Raw -Encoding UTF8
    Assert-Contains $log '开始优雅停机'
    Assert-Contains $log '后台服务已停止'
}

# ---------- 汇总 ----------
Write-Host ''
Write-Host '==== 汇总 ===='
$pass = @($script:Results | Where-Object Status -eq 'PASS').Count
$fail = @($script:Results | Where-Object Status -eq 'FAIL').Count
Write-Host "通过=$pass 失败=$fail 总数=$($script:Results.Count)"
$summaryPath = Join-Path $WorkDir 'cli-results.json'
$script:Results | ConvertTo-Json -Depth 4 | Set-Content -Path $summaryPath -Encoding UTF8
Write-Host "结果文件: $summaryPath"
if ($fail -gt 0) { exit 1 } else { exit 0 }