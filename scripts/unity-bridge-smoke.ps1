param([string]$Compiler)

$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
if (-not $Compiler) {
    $vswhere = Join-Path ${env:ProgramFiles(x86)} 'Microsoft Visual Studio/Installer/vswhere.exe'
    if (Test-Path -LiteralPath $vswhere) {
        $Compiler = & $vswhere -latest -products '*' -requires Microsoft.Component.MSBuild `
            -find 'MSBuild\Current\Bin\Roslyn\csc.exe' | Select-Object -First 1
    }
    if (-not $Compiler) {
        $Compiler = (Get-Command csc.exe -ErrorAction SilentlyContinue).Source
    }
}
if (-not $Compiler) {
    throw 'Install the Visual Studio C# build tools or pass -Compiler with the path to Roslyn csc.exe.'
}

Push-Location $repo
try {
    $output = Join-Path $repo 'target/unity-bridge'
    $null = New-Item -ItemType Directory -Force -Path $output
    cargo build --release --locked -p sim-ffi --target-dir $output
    if ($LASTEXITCODE -ne 0) { throw 'Could not build the native simulator.' }
    Copy-Item -LiteralPath (Join-Path $output 'release/sim_ffi.dll') -Destination $output -Force
    $exe = Join-Path $output 'SimBridgeSmoke.exe'
    & $Compiler /nologo /platform:x64 /out:$exe /warnaserror+ `
        unity/Assets/BoomSquad/SimNative.cs unity/Assets/BoomSquad/SimMatch.cs unity/Tests/SimBridgeSmoke.cs
    if ($LASTEXITCODE -ne 0) { throw 'Could not compile the C# simulator bridge.' }
    & $exe
    if ($LASTEXITCODE -ne 0) { throw 'The C# simulator bridge smoke test failed.' }
}
finally {
    Pop-Location
}
