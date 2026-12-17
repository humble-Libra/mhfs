# 本地快速构建 mhfs（只编当前平台，秒级完成）
#
# 多平台产物（windows/linux/darwin/freebsd 共 12 个目标）由 GitHub Actions 编译，
# 不要在本地循环交叉编译：每个新 GOOS/GOARCH 都要重编整套标准库，
# 在 Windows 上很容易长时间无输出（看起来像卡死）。
#
# 用法：
#   pwsh -File .\build.ps1                  # 用 git describe 推断版本，windows/amd64
#   pwsh -File .\build.ps1 -Version v1.2.3  # 指定版本
#   pwsh -File .\build.ps1 -Arch 386        # 指定架构（amd64 / 386 / arm64）
#   pwsh -File .\build.ps1 -Ci              # 不在本地编译，直接触发 CI 多平台构建
#   pwsh -File .\build.ps1 -Upx             # 编完再用 UPX 压缩（需自行安装 upx）
#
# 体积说明：Go 的 net/http + crypto + html/template 决定了裸二进制下限在 7MB 左右；
# -s -w 去掉符号表和 DWARF 能省约 3MB，所以千万不要直接 go build 就发出去。
# 需要更小就用 -Upx（约 2.5MB），代价是启动时解压、个别杀软会误报。
param(
    [string]$Version = "",
    [ValidateSet("amd64", "386", "arm64")][string]$Arch = "amd64",
    [switch]$Ci,
    [switch]$Upx,
    [switch]$NoGui
)
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $MyInvocation.MyCommand.Path

# -Ci：交给 GitHub Actions，本地零编译
if ($Ci) {
    if (-not (Get-Command gh -ErrorAction SilentlyContinue)) {
        throw "未找到 gh，请先安装 GitHub CLI：winget install GitHub.cli"
    }
    Push-Location $root
    try {
        gh workflow run build.yml --ref main
        gh run list --workflow build.yml --limit 3
    } finally { Pop-Location }
    Write-Host "已触发 CI，产物在 Actions 的 Artifacts 中下载；推到 main 成功后会自动打 tag 并发 Release。"
    exit 0
}

# 找 go：环境变量 > 仓库上级的 toolchain > PATH
$go = $env:MHFS_GO
if (-not $go) {
    $cand = Join-Path (Split-Path -Parent $root) "agent\toolchain\go\bin\go.exe"
    if (Test-Path $cand) { $go = $cand } else { $go = "go" }
}

$env:CGO_ENABLED = "0"
$env:GOOS        = "windows"
$env:GOARCH      = $Arch

# 没指定版本就取 tag；没有 tag 就取 commit
if (-not $Version) {
    Push-Location $root
    try {
        $Version = (git describe --tags --always --dirty 2>$null)
        if (-not $Version) { $Version = "dev" }
    } catch { $Version = "dev" } finally { Pop-Location }
}

$dist = Join-Path $root "dist"
$out  = Join-Path $dist "mhfs.exe"
New-Item -ItemType Directory -Force -Path $dist | Out-Null

Push-Location $root
try {
    # -buildvcs=false：未提交改动多时避免 go 解析 git 状态失败
    & $go build -trimpath -buildvcs=false -ldflags "-s -w -buildid= -X main.version=$Version" -o $out .
    if ($LASTEXITCODE -ne 0) { throw "build failed" }

    $f = Get-Item $out
    Write-Host ("built dist\mhfs.exe  {0:N0} bytes ({1:N1} MB)  version={2}  windows/{3}" -f $f.Length, ($f.Length / 1MB), $Version, $Arch)

    # GUI 版：与控制台版同一份代码，仅链接参数不同 —— -H=windowsgui 不弹黑框。
    # Windows 下两个 exe 默认都优先进入图形窗口（-console 强制控制台）；guiDefault=1 仍保留作为显式标记
    $gui = $null
    if (-not $NoGui) {
        $guiOut = Join-Path $dist "mhfs-gui.exe"
        & $go build -trimpath -buildvcs=false -ldflags "-s -w -buildid= -H=windowsgui -X main.version=$Version -X main.guiDefault=1" -o $guiOut .
        if ($LASTEXITCODE -ne 0) { throw "gui build failed" }
        $gui = Get-Item $guiOut
        Write-Host ("built dist\mhfs-gui.exe  {0:N0} bytes ({1:N1} MB)  version={2}  windows/{3}" -f $gui.Length, ($gui.Length / 1MB), $Version, $Arch)
    }

    if ($Upx) {
        $upx = Get-Command upx -ErrorAction SilentlyContinue
        if (-not $upx) {
            Write-Warning "未找到 upx，已跳过压缩；安装：winget install upx"
        } else {
            $targets = @($out)
            if ($gui) { $targets += $gui.FullName }
            foreach ($t in $targets) {
                $before = (Get-Item $t).Length
                & $upx.Source --best --lzma $t | Out-Null
                if ($LASTEXITCODE -ne 0) { Write-Warning "upx 压缩失败，保留未压缩产物: $t" }
                $after = (Get-Item $t).Length
                Write-Host ("upx: {0}: {1:N1} MB -> {2:N1} MB" -f (Split-Path -Leaf $t), ($before / 1MB), ($after / 1MB))
            }
        }
    }
} finally {
    Pop-Location
}
