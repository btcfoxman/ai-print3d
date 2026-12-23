$ErrorActionPreference = 'Stop'
Set-Location -LiteralPath $PSScriptRoot
py -3.12 -m venv .venv
if ($LASTEXITCODE -ne 0) { throw 'Install Python 3.12 x64 and Python Launcher first.' }
& '.\.venv\Scripts\python.exe' -m pip install --no-index --find-links wheels --only-binary=:all: -r requirements.txt
if ($LASTEXITCODE -ne 0) { throw 'Offline installation failed' }
if (-not (Test-Path -LiteralPath node.json)) { Copy-Item -LiteralPath node.example.json -Destination node.json }
Write-Host 'Edit node.json, then run Start.cmd.'
