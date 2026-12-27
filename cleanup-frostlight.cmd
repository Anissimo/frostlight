@echo off
chcp 65001 >nul
rem Положи этот файл в папку Minecraft (где versions и mods) и запусти.
set "FL_SELF=%~f0"
if not defined FL_ROOT set "FL_ROOT=%~dp0."
powershell -NoProfile -ExecutionPolicy Bypass -Command "iex (([IO.File]::ReadAllText($env:FL_SELF) -split '(?m)^#PS\r?$',2)[1])"
if not defined FL_YES pause
exit /b
#PS
[Console]::OutputEncoding = [Text.Encoding]::UTF8
$root = (Resolve-Path -LiteralPath $env:FL_ROOT).Path
$trash = Join-Path $root ('frostlight-removed-' + (Get-Date -Format 'yyyyMMdd-HHmmss'))
$found = New-Object Collections.Generic.List[string]

function Add-Target($path) {
    if (Test-Path -LiteralPath $path) { $found.Add((Resolve-Path -LiteralPath $path).Path) }
}

# Старая установка прямо в папку: берём только то, что записал сам установщик
foreach ($folder in @($root, (Join-Path $root 'frostlight'))) {
    $statePath = Join-Path $folder '.frostlight.json'
    if (-not (Test-Path -LiteralPath $statePath)) { continue }
    $state = Get-Content -Raw -Encoding UTF8 -LiteralPath $statePath | ConvertFrom-Json
    if ($state.files) { $state.files.PSObject.Properties | ForEach-Object { Add-Target (Join-Path $folder $_.Name) } }
    if ($state.defaults) {
        # пустое значение значит, что файл был у тебя до установки
        $state.defaults.PSObject.Properties | Where-Object { $_.Value } | ForEach-Object { Add-Target (Join-Path $folder $_.Name) }
    }
    Add-Target $statePath
    Add-Target (Join-Path $folder '.frostlight-backup')
}
Add-Target (Join-Path $root 'versions\Frostlight SMP')
Add-Target (Join-Path $root 'versions\neoforge-21.1.267')
$settings = Join-Path $env:APPDATA 'Frostlight'

if ($found.Count -eq 0 -and -not (Test-Path -LiteralPath $settings)) {
    Write-Host "Здесь нечего убирать: $root"
    return
}
Write-Host "Уберу из $root в папку $(Split-Path $trash -Leaf):"
$found | ForEach-Object { Write-Host ('  ' + $_.Substring($root.Length + 1)) }
Write-Host "Плюс настройки установщика и профиль Frostlight SMP. Свои миры из версии Frostlight SMP тоже переедут."
if (-not $env:FL_YES -and (Read-Host 'Продолжить? (y/n)') -ne 'y') { return }

if (-not $env:FL_YES) { Get-Process -Name 'Frostlight-Setup*' -ErrorAction SilentlyContinue | Stop-Process -Force }
foreach ($path in $found) {
    if (-not (Test-Path -LiteralPath $path)) { continue }
    $destination = Join-Path $trash $path.Substring($root.Length + 1)
    New-Item -ItemType Directory -Force -Path (Split-Path $destination) | Out-Null
    Move-Item -LiteralPath $path -Destination $destination
}
foreach ($name in 'launcher_profiles.json', 'launcher_profiles_microsoft_store.json') {
    $profiles = Join-Path $root $name
    if (-not (Test-Path -LiteralPath $profiles)) { continue }
    $document = Get-Content -Raw -Encoding UTF8 -LiteralPath $profiles | ConvertFrom-Json
    if ($document.profiles -and $document.profiles.PSObject.Properties['frostlight']) {
        Copy-Item -LiteralPath $profiles -Destination "$profiles.before-cleanup" -Force
        $document.profiles.PSObject.Properties.Remove('frostlight')
        [IO.File]::WriteAllText($profiles, ($document | ConvertTo-Json -Depth 20))
    }
}
if (Test-Path -LiteralPath $settings) { Remove-Item -LiteralPath $settings -Recurse -Force }
Write-Host "Готово. Всё убранное лежит в $trash, если не нужно, удали эту папку."
