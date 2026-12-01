//go:build windows

package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"time"
)

func platformProjectHistory(ctx context.Context) projectHistory {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	const script = `
$ErrorActionPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$root = 'HKCU:\Software\Image-Line'
$recent = @()
$folders = @()
$roots = @([Environment]::GetFolderPath('MyDocuments') + '\Image-Line\FL Studio')
$shared = Get-ItemPropertyValue -Path ($root + '\Shared\Paths') -Name 'Shared data'
if ($shared) { $roots += [string]$shared }
foreach ($install in (Get-ChildItem -LiteralPath $root | Where-Object { $_.PSChildName -match '^FL Studio [0-9]+' })) {
    $location = $root + '\' + $install.PSChildName
    $mru = Get-ItemProperty -LiteralPath ($location + '\MRU')
    foreach ($item in $mru.PSObject.Properties) {
        if ($item.Name -match '^[0-9]+$' -and $item.Value -is [string]) { $recent += $item.Value }
    }
    $folder = Get-ItemPropertyValue -LiteralPath ($location + '\General\FruityLoopsMainForm') -Name 'LastProjectPath'
    if ($folder) { $folders += [string]$folder }
}
@{recent=@($recent);folders=@($folders);data_roots=@($roots)} | ConvertTo-Json -Compress
`
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	hideConsole(cmd)
	out, err := cmd.Output()
	var history projectHistory
	if err == nil {
		json.Unmarshal(out, &history)
	}
	return history
}
