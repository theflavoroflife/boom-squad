param([switch]$Archive)

# 给 Unity 编辑器准备原生插件：编 release 的 sim_ffi.dll，放进 unity/Assets/Plugins/x86_64/。
# Unity 会把 Plugins/<平台名>/ 下的 DLL 当成只给那个平台的插件，编辑器里按 Play 就能 DllImport("sim_ffi")。
# 改过 crates/sim-ffi 之后要重跑一次 —— 编辑器不会自己编 Rust。
# Rust 不在 PATH 上时按 C:\Rust 找（本机的装法）。
#
# -Archive：不碰 Plugins，把这份 DLL 按 SIM_VERSION 存进 target/sim-archive-unity/v<N>/sim_ffi.dll
# （版本归档，OVERVIEW §16.1；和 scripts/sim-archive.sh 存 wasm 是同一件事）。**要在升 SIM_VERSION 之前跑。**
# 打包后的程序放旧录像时按录像头部的版本号挑那个目录（Replay.SelectArchive → BOOM_SQUAD_SIM_DIR）。

$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
$cargo = Get-Command cargo -ErrorAction SilentlyContinue
if (-not $cargo) {
    $candidate = 'C:\Rust\cargo\bin\cargo.exe'
    if (-not (Test-Path -LiteralPath $candidate)) {
        throw 'cargo not found on PATH and not at C:\Rust\cargo\bin\cargo.exe.'
    }
    $env:PATH = "C:\Rust\cargo\bin;$env:PATH"
    $env:CARGO_HOME = 'C:\Rust\cargo'
    $env:RUSTUP_HOME = 'C:\Rust\rustup'
}

Push-Location $repo
try {
    $output = Join-Path $repo 'target/unity-bridge'
    $null = New-Item -ItemType Directory -Force -Path $output
    cargo build --release --locked -p sim-ffi --target-dir $output
    if ($LASTEXITCODE -ne 0) { throw 'Could not build the native simulator.' }

    if ($Archive) {
        $lib = Get-Content -LiteralPath (Join-Path $repo 'crates/sim/src/lib.rs') -Raw
        if ($lib -notmatch 'pub const SIM_VERSION: u32 = (\d+);') { throw 'Cannot read SIM_VERSION from crates/sim/src/lib.rs.' }
        $dir = Join-Path $repo ("target/sim-archive-unity/v" + $Matches[1])
        $null = New-Item -ItemType Directory -Force -Path $dir
        Copy-Item -LiteralPath (Join-Path $output 'release/sim_ffi.dll') -Destination (Join-Path $dir 'sim_ffi.dll') -Force
        Write-Host "sim_ffi.dll -> $dir"
        return
    }

    $pluginDir = Join-Path $repo 'unity/Assets/Plugins/x86_64'
    $null = New-Item -ItemType Directory -Force -Path $pluginDir
    $dll = Join-Path $pluginDir 'sim_ffi.dll'
    Copy-Item -LiteralPath (Join-Path $output 'release/sim_ffi.dll') -Destination $dll -Force

    $size = [math]::Round((Get-Item -LiteralPath $dll).Length / 1KB)
    Write-Host "sim_ffi.dll -> unity/Assets/Plugins/x86_64/  ($size KB)"
    Write-Host 'Unity: create the project at G:\Game\unity (Built-in pipeline), add an empty object with BoomSquadRunner, tick hotSeat, Play.'
}
finally {
    Pop-Location
}
