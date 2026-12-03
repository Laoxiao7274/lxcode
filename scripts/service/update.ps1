# update.ps1 —— 更新服务二进制（对齐参考项目 scripts/container/update.sh：
# 停服务 → 校验 → 原子替换 → 起服务 → 健康验收 → 失败自动回滚）。
# 用法（管理员 PowerShell）：
#   .\update.ps1 -File .\lxcode.exe                # 直接更新
#   .\update.ps1 -File .\lxcode.exe -Sha256 <hex>  # 先校验哈希再更新
param(
    [Parameter(Mandatory = $true)][string]$File,
    [string]$Sha256 = "",
    [string]$Addr = "127.0.0.1:7789"
)

$ErrorActionPreference = "Stop"
$svc = "lxcode"
$root = Join-Path $env:ProgramData $svc
$exe = "$root\bin\lxcode.exe"
$bak = "$root\bin\lxcode.exe.bak"

# Wait-Stopped 等服务真正停下（SCM stop 异步；exe 还被占用时替换会失败）。
function Wait-Stopped([string]$name, [int]$timeoutSec) {
    $deadline = (Get-Date).AddSeconds($timeoutSec)
    while ((Get-Service -Name $name -ErrorAction SilentlyContinue).Status -ne "Stopped") {
        if ((Get-Date) -gt $deadline) { return }
        Start-Sleep -Milliseconds 300
    }
}

# Wait-Healthy 起服务后等它健康：--probe 小重试循环（5 次 × 2s，共 ~10s 窗口）。
# 固定 Sleep 2s 只等一次不够——大库首次迁移 >2s 时健康服务会被判死回滚。
# 退出码 0/2 都算服务本身健康（2=没配模型）。
function Wait-Healthy([string]$exe, [string]$addr) {
    for ($i = 1; $i -le 5; $i++) {
        & $exe --probe $addr 2>$null | Out-Null
        if ($LASTEXITCODE -eq 0 -or $LASTEXITCODE -eq 2) { return $LASTEXITCODE }
        Start-Sleep -Seconds 2
    }
    return $LASTEXITCODE
}

if (-not ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
        ).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Host "需要管理员权限" -ForegroundColor Red
    exit 1
}
if (-not (Test-Path $File)) {
    Write-Host "新二进制不存在: $File" -ForegroundColor Red
    exit 1
}
if (-not (Test-Path $exe)) {
    Write-Host "服务未安装（$exe 不存在）——先 .\install.ps1" -ForegroundColor Red
    exit 1
}

# 哈希校验（对齐 update.sh --sha256：传输完整性在动手前确认）
if ($Sha256 -ne "") {
    $actual = (Get-FileHash $File -Algorithm SHA256).Hash.ToLower()
    if ($actual -ne $Sha256.ToLower()) {
        Write-Host "SHA256 不符（期望 $Sha256，实际 $actual）——拒绝更新" -ForegroundColor Red
        exit 1
    }
    Write-Host "SHA256 校验通过"
}

# 停服务（exe 被服务进程占用时 Copy-Item 会失败——先停）
sc.exe stop $svc | Out-Null
Wait-Stopped $svc 15

# 备份 → 替换（备份保留一份，验收失败时回滚用）
Copy-Item $exe $bak -Force
Copy-Item $File $exe -Force
Write-Host "二进制已替换"

# 起服务 + 验收
sc.exe start $svc | Out-Null

Wait-Healthy $exe $Addr | Out-Null
if ($LASTEXITCODE -le 2) {  # 0=全好 2=没配模型（都算服务本身健康）
    Write-Host "`n更新完成（旧版本备份在 $bak）" -ForegroundColor Green
    exit 0
}

# 验收失败：自动回滚（对齐 deploy.sh 的失败回退）
Write-Host "`n验收失败——回滚到上一版本" -ForegroundColor Red
sc.exe stop $svc | Out-Null
Wait-Stopped $svc 15
Copy-Item $bak $exe -Force
sc.exe start $svc | Out-Null
Wait-Healthy $exe $Addr | Out-Null
if ($LASTEXITCODE -le 2) {
    Write-Host "已回滚到旧版本" -ForegroundColor Yellow
} else {
    Write-Host "回滚后验收也失败——查看日志: $root\logs\lxcode.log" -ForegroundColor Red
}
exit 1
