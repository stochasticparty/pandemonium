# Installs Pandemonium on Windows.
#   irm https://raw.githubusercontent.com/stochasticparty/pandemonium/main/install.ps1 | iex
# Set $env:PANDEMONIUM_BIN to choose the folder.
& {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue'
  $downloads = if ($env:PANDEMONIUM_DOWNLOAD) { $env:PANDEMONIUM_DOWNLOAD } else { 'https://github.com/stochasticparty/pandemonium/releases/latest/download' }
  $bin = if ($env:PANDEMONIUM_BIN) { $env:PANDEMONIUM_BIN } else { Join-Path $env:LOCALAPPDATA 'Programs\pandemonium' }
  $machine = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
  $arch = switch ($machine) {
    'AMD64' { 'amd64' }
    'ARM64' { 'arm64' }
    default { throw "There is no build for $machine" }
  }
  $name = "pandemonium_windows_$arch.exe"
  if (-not (Get-Command git -ErrorAction SilentlyContinue)) { Write-Warning 'Git is not installed yet, and Pandemonium needs it' }

  New-Item -ItemType Directory -Force $bin | Out-Null
  $temporary = Join-Path $bin "download-$PID.exe"
  $sums = Join-Path $bin "checksums-$PID.txt"
  try {
    Invoke-WebRequest -UseBasicParsing "$downloads/checksums.txt" -OutFile $sums
    Invoke-WebRequest -UseBasicParsing "$downloads/$name" -OutFile $temporary
    $line = Get-Content $sums | Where-Object { ($_ -split '\s+')[1] -eq $name }
    if (-not $line) { throw "There is no build for windows/$arch in this release" }
    if ((Get-FileHash $temporary -Algorithm SHA256).Hash -ne ($line -split '\s+')[0]) { throw 'The download does not match its checksum' }
    $target = Join-Path $bin 'pandemonium.exe'
    # A running program can be moved aside but not replaced. Several older ones may still be running.
    Remove-Item "$target.old*" -Force -ErrorAction SilentlyContinue
    $old = "$target.old-$([DateTime]::Now.Ticks)"
    if (Test-Path $target) { Move-Item $target $old }
    try {
      Move-Item $temporary $target
    } catch {
      if (Test-Path $old) { Move-Item $old $target }
      throw
    }
    Write-Host "Installed Pandemonium $(& $target version) in $bin"
  } finally {
    Remove-Item $temporary, $sums -Force -ErrorAction SilentlyContinue
  }

  $path = [Environment]::GetEnvironmentVariable('Path', 'User')
  if (($path -split ';') -notcontains $bin) {
    # Through the registry, because entries such as %USERPROFILE%\bin have to stay as they are.
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    $stored = $key.GetValue('Path', '', 'DoNotExpandEnvironmentNames')
    $key.SetValue('Path', "$stored;$bin".TrimStart(';'), 'ExpandString')
    $key.Close()
    # Changing any variable this way tells running programs that the PATH is new.
    [Environment]::SetEnvironmentVariable('PANDEMONIUM_INSTALLED', $null, 'User')
    Write-Host 'Added it to your PATH. Open a new terminal to use it.'
  }
  $env:Path = "$env:Path;$bin"
  Write-Host 'Next, run this in a repository your team shares: pandemonium init'
}
