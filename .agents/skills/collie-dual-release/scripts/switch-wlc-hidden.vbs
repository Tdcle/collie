Option Explicit
Dim shell, fso, pattern, sha, session, exe, script, command
If WScript.Arguments.Count <> 2 Then WScript.Quit 2
sha = WScript.Arguments(0)
session = WScript.Arguments(1)
Set pattern = New RegExp
pattern.Pattern = "^[0-9a-fA-F]{64}$"
If Not pattern.Test(sha) Or session <> "1" Then WScript.Quit 2

Set shell = CreateObject("WScript.Shell")
Set fso = CreateObject("Scripting.FileSystemObject")
exe = shell.ExpandEnvironmentStrings("%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe")
script = fso.BuildPath(fso.GetParentFolderName(WScript.ScriptFullName), "switch-wlc.ps1")
command = """" & exe & """ -NoProfile -NonInteractive -WindowStyle Hidden -File """ & script & _
          """ -Sha256 " & sha & " -SessionId " & session
' Hide at process creation and report the real switch result to Task Scheduler.
WScript.Quit shell.Run(command, 0, True)
