$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$script:stage = 'dialog'
$script:scope = $null

try {
    Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes, System.Windows.Forms
    Add-Type @'
using System;
using System.Runtime.InteropServices;
public static class FruityTrackWindows {
    [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")] public static extern IntPtr GetAncestor(IntPtr h, uint flag);
    [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);
}
'@
    $target = [IntPtr][Convert]::ToInt64($env:FRUITYTRACK_AUTO_WINDOW, 16)
    $expectedPid = [uint32]$env:FRUITYTRACK_AUTO_PID
    $projectTitle = $env:FRUITYTRACK_AUTO_TITLE
    $wav = $env:FRUITYTRACK_AUTO_WAV
    $bones = $env:FRUITYTRACK_AUTO_BONES

    function Stage([string]$name) {
        $script:stage = $name
        [Console]::WriteLine("stage:$name")
    }

    function Title($element) { (($element.Current.Name -replace '&', '').Trim() -replace '[.…]+$', '') }

    function Foreground {
        $hwnd = [FruityTrackWindows]::GetForegroundWindow()
        if ($hwnd -eq [IntPtr]::Zero) { return }
        [uint32]$ownerPid = 0
        [void][FruityTrackWindows]::GetWindowThreadProcessId($hwnd, [ref]$ownerPid)
        if ($ownerPid -ne $expectedPid -or [FruityTrackWindows]::GetAncestor($hwnd, 3) -ne $target) {
            throw 'The target FL Studio window lost focus. Automation stops without activating any other window.'
        }
        $main = [System.Windows.Automation.AutomationElement]::FromHandle($target)
        if ($main.Current.Name -cne $projectTitle) { throw 'The current project or its main window title changed.' }
        return [System.Windows.Automation.AutomationElement]::FromHandle($hwnd)
    }

    function Controls($window) {
        if ($null -eq $window) { return }
        $elements = $window.FindAll([System.Windows.Automation.TreeScope]::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
        foreach ($element in $elements) {
            if ($element.Current.ProcessId -eq $expectedPid) { $element }
        }
    }

    function Find-Control($window, [string]$type, [string]$names) {
        $matches = @(Controls $window | Where-Object {
            $_.Current.ControlType.ProgrammaticName -eq "ControlType.$type" -and (Title $_) -match $names
        })
        if ($matches.Count -ne 1) { throw "Expected one $type matching $names; got $($matches.Count)." }
        return $matches[0]
    }

    function Require-Focus($window) {
        $active = Foreground
        if ($null -eq $active -or $active.Current.NativeWindowHandle -ne $window.Current.NativeWindowHandle) {
            throw 'The active dialog changed before an action.'
        }
    }

    function Invoke-Control($window, $element) {
        Require-Focus $window
        $pattern = $null
        if ($element.TryGetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern, [ref]$pattern)) {
            $pattern.Invoke()
            return
        }
        throw "The control $(Title $element) cannot be invoked."
    }

    function Wait-Window([int]$seconds, [scriptblock]$condition) {
        $until = [Diagnostics.Stopwatch]::StartNew()
        while ($until.Elapsed.TotalSeconds -lt $seconds) {
            $current = Foreground
            if ($null -ne $current) {
                $script:scope = $current
                if (& $condition $current) { return $current }
            }
            Start-Sleep -Milliseconds 180
        }
        throw "Expected dialog did not appear at stage $script:stage."
    }

    function Set-Destination($dialog, [string]$destination, [bool]$folder) {
        $inputs = @(Controls $dialog | Where-Object {
            $_.Current.AutomationId -eq $(if ($folder) { '1152' } else { 'FileNameControlHost' })
        })
        if ($inputs.Count -ne 1) {
            Controls $dialog | Where-Object { $_.Current.AutomationId -in '1001','1152','FileNameControlHost' } | ForEach-Object {
                [Console]::WriteLine(('candidate: {0} [{1}] id={2} hwnd={3} focusable={4}' -f (Title $_), $_.Current.ControlType.ProgrammaticName, $_.Current.AutomationId, $_.Current.NativeWindowHandle, $_.Current.IsKeyboardFocusable))
            }
            throw "Could not identify the native file or folder name field (found $($inputs.Count))."
        }
        Require-Focus $dialog
        $inputs[0].SetFocus()
        $previousClipboard = [System.Windows.Forms.Clipboard]::GetDataObject()
        try {
            [System.Windows.Forms.Clipboard]::SetText($destination)
            [System.Windows.Forms.SendKeys]::SendWait('^a')
            [System.Windows.Forms.SendKeys]::SendWait('^v')
            Require-Focus $dialog
            [System.Windows.Forms.SendKeys]::SendWait('{ENTER}')
        } finally {
            if ($null -ne $previousClipboard) {
                [System.Windows.Forms.Clipboard]::SetDataObject($previousClipboard, $true)
            }
        }
        if ($folder) {
            $selected = Wait-Window 10 { param($w)
                $w.Current.NativeWindowHandle -eq $dialog.Current.NativeWindowHandle -and
                @(Controls $w | Where-Object {
                    $_.Current.ControlType -eq [System.Windows.Automation.ControlType]::Button -and
                    (Title $_) -match '^(Select Folder|Выбор папки|Выбрать папку)$'
                }).Count -eq 1
            }
            $confirm = Find-Control $selected 'Button' '^(Select Folder|Выбор папки|Выбрать папку)$'
            Invoke-Control $selected $confirm
        }
    }

    function Set-Check($dialog, [string]$name, [bool]$enabled) {
        $control = Find-Control $dialog 'CheckBox' $name
        $toggle = $control.GetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern)
        $desired = if ($enabled) { 'On' } else { 'Off' }
        if ($toggle.Current.ToggleState.ToString() -ne $desired) {
            Require-Focus $dialog
            $toggle.Toggle()
        }
        if ($toggle.Current.ToggleState.ToString() -ne $desired) { throw "Could not verify $name." }
    }

    function Setting-Is($control, [string]$value) {
        $selected = $null
        if ($control.TryGetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern, [ref]$selected)) {
            if ($selected.Current.Value.Trim() -match $value) { return $true }
        }
        if ($control.TryGetCurrentPattern([System.Windows.Automation.SelectionPattern]::Pattern, [ref]$selected)) {
            $items = @($selected.Current.GetSelection())
            if ($items.Count -eq 1 -and (Title $items[0]) -match $value) { return $true }
        }
        return $false
    }

    function Set-Option($dialog, [string]$name, [string]$value, [bool]$change) {
        $choices = @(Controls $dialog | Where-Object {
            $_.Current.ControlType -eq [System.Windows.Automation.ControlType]::ComboBox -and (Title $_) -match $name
        })
        if ($choices.Count -ne 1) { throw "Could not identify the $name setting." }
        $control = $choices[0]
        if (Setting-Is $control $value) { return }
        if ($change) {
            $expander = $control.GetCurrentPattern([System.Windows.Automation.ExpandCollapsePattern]::Pattern)
            Require-Focus $dialog
            $expander.Expand()
            $item = Find-Control $control 'ListItem' $value
            Require-Focus $dialog
            $item.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern).Select()
            if (Setting-Is $control $value) { return }
        }
        throw "Could not verify $value."
    }

    function Choose-Menu([string]$name, [bool]$open) {
        $armed = Wait-Window 10 { param($w)
            @(Controls $w | Where-Object {
                $_.Current.ControlType -eq [System.Windows.Automation.ControlType]::MenuItem -and (Title $_) -match $name
            }).Count -eq 1
        }
        $element = Find-Control $armed 'MenuItem' $name
        $expanded = $null
        if ($open -and $element.TryGetCurrentPattern([System.Windows.Automation.ExpandCollapsePattern]::Pattern, [ref]$expanded)) {
            Require-Focus $armed
            $expanded.Expand()
        } else {
            Invoke-Control $armed $element
        }
    }

    Stage 'dialog'
    $destination = Wait-Window 12 { param($w) $w.Current.ClassName -eq '#32770' -and (Title $w) -match '^(Save As|Export WAV|Export audio|Сохранить как|Сохранение файла|Сохранение)(\b|$)' }
    Set-Destination $destination $wav $false

    Stage 'settings'
    $render = Wait-Window 12 { param($w) (Title $w) -match '^Rendering to\b.*\bStems\b' }
    Set-Option $render '^Mode:?$' '^Song selection$' $false
    Set-Option $render '^Tail:?$' '^Cut remainder$' $true
    $waveSelected = Find-Control $render 'RadioButton' '^WAV$'
    $selection = $waveSelected.GetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern)
    if (!$selection.Current.IsSelected) { throw 'Could not verify WAV format.' }
    Set-Check $render '^Split Mixer Tracks$' $true
    Set-Check $render '^Dithering$' $false
    Set-Check $render '^Enable insert effects$' $true
    $start = Find-Control $render 'Button' '^Start$'

    Stage 'render'
    Invoke-Control $render $start
    [void](Wait-Window 1800 { param($w)
        $w.Current.NativeWindowHandle -eq $target.ToInt64() -and
        $null -ne (Get-ChildItem -LiteralPath ([IO.Path]::GetDirectoryName($wav)) -Filter 'Stems - *.wav' -File | Select-Object -First 1)
    })

    Stage 'bones-menu'
    Choose-Menu '^File$' $true
    Choose-Menu '^Export$' $true
    Choose-Menu '^Project Bones$' $false

    Stage 'bones-folder'
    $folder = Wait-Window 12 { param($w) $w.Current.ClassName -eq '#32770' -and (Title $w) -match '^(Select Folder|Browse For Folder|Project Bones|Export project bones|Выбор папки|Обзор папок|Выбрать папку)$' }
    Set-Destination $folder $bones $true

    Stage 'bones-write'
    [void](Wait-Window 20 { param($w)
        $w.Current.NativeWindowHandle -eq $target.ToInt64() -and
        $null -ne (Get-ChildItem -LiteralPath $bones -Recurse -File | Where-Object { $_.Extension -in '.fst', '.fsc' } | Select-Object -First 1)
    })
    [Console]::WriteLine('complete')
    exit 0
} catch {
    [Console]::WriteLine(('error:{0}: {1}' -f $script:stage, $_.Exception.Message))
    if ($null -ne $script:scope) {
        try {
            [Console]::WriteLine(('window: {0} [{1}]' -f (Title $script:scope), $script:scope.Current.ClassName))
            Controls $script:scope | Where-Object { $_.Current.Name } | Select-Object -First 40 | ForEach-Object {
                [Console]::WriteLine(('control: {0} [{1}] id={2} offscreen={3}' -f (Title $_), $_.Current.ControlType.ProgrammaticName, $_.Current.AutomationId, $_.Current.IsOffscreen))
            }
        } catch { }
    }
    exit 1
}
