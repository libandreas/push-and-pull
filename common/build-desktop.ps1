<#
Run the commands below from the project root. Both hosts need Go 1.27.1 or
newer on PATH, writable project and temporary directories, and network access
for dependencies that are not already cached.

Windows
  powershell -NoProfile -ExecutionPolicy Bypass -File ./common/build-desktop.ps1
  Windows PowerShell requires System.Drawing to generate icons.
  The first build downloads Windows SDK BuildTools from NuGet into .tmp/.
  To use an installed SDK, pass -WindowsSdkBin followed by the directory
  containing makeappx.exe and its supporting files.

Linux
  pwsh -NoProfile -File ./common/build-desktop.ps1
  Install PowerShell 7 (pwsh), the MSIX SDK with packing support (makemsix),
  ImageMagick 7 (magick) and time zone data for Europe/Athens (tzdata).
  Make sure pwsh, makemsix and magick are on PATH.
#>
param(
    [string]$WindowsSdkBin
)

$ErrorActionPreference = 'Stop'
$project = Split-Path -Parent $PSScriptRoot
[xml]$manifest = Get-Content -Raw -Encoding utf8 -LiteralPath (Join-Path $project 'desktop/AppxManifest.xml')
$app = $manifest.Package.Applications.Application
$iconPath = Join-Path $project ($manifest.DocumentElement.GetAttribute('icon', 'urn:ceres-assistant:desktop-build'))
$menuIcon = $manifest.DocumentElement.GetAttribute('menuIcon', 'urn:ceres-assistant:desktop-build')
$menuIconPath = if ($menuIcon) { Join-Path $project $menuIcon } else { $iconPath }
$hostWindows = $env:OS -eq 'Windows_NT'
if (-not $hostWindows -and -not $IsLinux) { throw 'Windows packages can be built on Windows or Linux.' }

$requiredTools = [ordered]@{
    go = 'Install Go 1.27.1 or newer from https://go.dev/doc/install and reopen your terminal.'
}
if ($hostWindows) {
    $requiredTools.go = 'Run winget install --id GoLang.Go -e or install the MSI from https://go.dev/dl/, then reopen your terminal.'
} else {
    $requiredTools['makemsix'] = 'Build the Microsoft MSIX SDK with packing support using https://github.com/microsoft/msix-packaging and add the directory containing makemsix to PATH.'
    $requiredTools['magick'] = 'Install ImageMagick 7 using https://imagemagick.org/script/download.php#linux and add the directory containing magick to PATH.'
}
foreach ($tool in $requiredTools.Keys) {
    try {
        Get-Command $tool -CommandType Application -ErrorAction Stop | Out-Null
    } catch [System.Management.Automation.CommandNotFoundException] {
        throw "command not found: $tool`n$($_.Exception.Message)`n$($requiredTools[$tool])"
    }
}
if ($hostWindows) {
    if (-not $WindowsSdkBin) {
        $sdkVersion = '10.0.26100.9457'
        $sdkRoot = Join-Path $project ".tmp/windows-sdk-$sdkVersion"
        $WindowsSdkBin = Join-Path $sdkRoot 'bin/10.0.26100.0/x64'
        if (-not (Test-Path -LiteralPath (Join-Path $sdkRoot 'ready'))) {
            New-Item -ItemType Directory -Force -Path $sdkRoot | Out-Null
            $sdkArchive = Join-Path $sdkRoot 'sdk.zip'
            Write-Host "Downloading Microsoft Windows SDK BuildTools $sdkVersion"
            Invoke-WebRequest -Uri "https://api.nuget.org/v3-flatcontainer/microsoft.windows.sdk.buildtools/$sdkVersion/microsoft.windows.sdk.buildtools.$sdkVersion.nupkg" -OutFile $sdkArchive
            Expand-Archive -LiteralPath $sdkArchive -DestinationPath $sdkRoot -Force
            if (-not (Test-Path -LiteralPath (Join-Path $WindowsSdkBin 'makeappx.exe'))) { throw "SDK package is missing makeappx.exe in $WindowsSdkBin. Install the Windows SDK from https://developer.microsoft.com/windows/downloads/windows-sdk/ and pass its x64 tools directory with -WindowsSdkBin." }
            New-Item -ItemType File -Path (Join-Path $sdkRoot 'ready') -Force | Out-Null
        }
    }
    if (-not (Test-Path -LiteralPath (Join-Path $WindowsSdkBin 'makeappx.exe'))) { throw "Missing Windows SDK tool: $WindowsSdkBin\makeappx.exe. Install the Windows SDK from https://developer.microsoft.com/windows/downloads/windows-sdk/ and pass its x64 tools directory with -WindowsSdkBin." }
}
$now = [System.TimeZoneInfo]::ConvertTimeBySystemTimeZoneId([DateTime]::UtcNow, $(if ($hostWindows) { 'GTB Standard Time' } else { 'Europe/Athens' }))
$year = $now.Year % 100
$month = $now.Month
$counter = 0
$statePath = Join-Path $project '.build-version.json'
if (Test-Path -LiteralPath $statePath) {
    $previous = Get-Content -LiteralPath $statePath -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($previous.year -notmatch '^\d+$' -or $previous.month -notmatch '^\d+$' -or $previous.counter -notmatch '^\d+$') {
        throw 'Invalid build counter in .build-version.json.'
    }
    if ([int]$previous.year -eq $year -and [int]$previous.month -eq $month) {
        $counter = [long]$previous.counter + 1
    }
}
if ($counter -gt 65535) { throw 'The monthly build counter exceeds the MSIX limit of 65535.' }
$buildVersion = "$year.$month.$counter"
$utf8 = [System.Text.UTF8Encoding]::new($false)
$state = [ordered]@{ year = $year; month = $month; counter = $counter } | ConvertTo-Json
[IO.File]::WriteAllText($statePath, $state + "`n", $utf8)
$Version = "$buildVersion.0"
Write-Host "Build | version=$buildVersion | msix=$Version"
$previousOS = $env:GOOS
$previousArch = $env:GOARCH
$previousCGO = $env:CGO_ENABLED
Push-Location $project
$buildTimer = [Diagnostics.Stopwatch]::StartNew()
try {
    $env:CGO_ENABLED = '0'
    $architectures = @(
        'x64'
        # Windows 11 on Arm emulates x64, so a native build may be optional.
        # Uncomment the next line to include ARM64 in the build.
        # 'arm64'
    )
    $totalSteps = 1 + 2 * $architectures.Count
    Write-Host "[1/$totalSteps] go mod download -x"
    go mod download -x
    if ($LASTEXITCODE -ne 0) { throw 'Go dependency download failed.' }
    $env:GOOS = 'windows'
    $buildStep = 1
    $stagingRoot = [IO.Path]::GetFullPath([IO.Path]::GetTempPath())
    foreach ($architecture in $architectures) {
        $env:GOARCH = if ($architecture -eq 'x64') { 'amd64' } else { 'arm64' }
        $manifest.Package.Identity.ProcessorArchitecture = $architecture
        $destination = Join-Path $project 'dist/windows-amd64'
        $binaryName = if ($architecture -eq 'x64') { $app.Executable } else { "$($app.Id)_arm64.exe" }
        $binary = Join-Path $destination $binaryName
        New-Item -ItemType Directory -Force (Split-Path $binary) | Out-Null
        $flags = "-s -w -H=windowsgui -X main.buildVersion=$buildVersion"
        $buildStep++
        Write-Host ("[{0}/$totalSteps] go build -x | architecture={1} | elapsed={2:g}" -f $buildStep, $architecture, $buildTimer.Elapsed)
        $embedDump = [System.Collections.Generic.List[string]]::new()
        $previousErrorAction = $ErrorActionPreference
        try {
            # Windows PowerShell wraps redirected native stderr in ErrorRecord objects.
            $ErrorActionPreference = 'Continue'
            go build -x -mod=mod -trimpath -ldflags $flags -o $binary ./desktop 2>&1 | ForEach-Object {
                $line = $_.ToString()
                if ($embedDump.Count -gt 0) {
                    if ($line -ceq '}EOF' -or $line -ceq 'EOF') {
                        $embedDump.Clear()
                        return
                    }
                    if ($line -cmatch '^([{}]$|\s)') {
                        $embedDump.Add($line)
                        return
                    }
                    $embedDump | ForEach-Object { Write-Host $_ }
                    $embedDump.Clear()
                }
                if ($line.Replace('\', '/') -clike "cat >*/embedcfg << 'EOF' # internal") {
                    $embedDump.Add($line)
                } else {
                    Write-Host $line
                }
            }
        } finally {
            $ErrorActionPreference = $previousErrorAction
            $embedDump | ForEach-Object { Write-Host $_ }
        }
        if ($LASTEXITCODE -ne 0) { throw "Build failed for windows/$env:GOARCH" }
        Write-Host "Built windows/$env:GOARCH at $binary"
        $buildStep++
        Write-Host ("[{0}/$totalSteps] Preparing MSIX | architecture={1} | elapsed={2:g}" -f $buildStep, $architecture, $buildTimer.Elapsed)
        $staging = Join-Path $stagingRoot ('msix-{0}-{1}' -f $architecture, [Guid]::NewGuid().ToString('N'))
        New-Item -ItemType Directory -Path $staging | Out-Null
        try {
            $assetDirectory = Join-Path $staging 'Assets'
            New-Item -ItemType Directory -Force $assetDirectory | Out-Null
            Copy-Item -LiteralPath $binary -Destination (Join-Path $staging $app.Executable)

            $manifest.Package.Identity.Version = $Version
            $fileTypes = $manifest.SelectSingleNode('//*[local-name()="SupportedFileTypes"]')
            if ($fileTypes -and -not $fileTypes.HasChildNodes) {
                $typeSource = Get-Content -Raw -Encoding utf8 -LiteralPath (Join-Path $project 'www/text-file.js')
                $typeMap = [regex]::Match($typeSource, '(?s)const types = \{(.*?)\};')
                if (-not $typeMap.Success) { throw 'The supported document type map was not found.' }
                $extensions = @([regex]::Matches($typeMap.Groups[1].Value, "\b([a-z0-9]+):\s*'") | ForEach-Object { $_.Groups[1].Value }) + @('txt')
                foreach ($extension in ($extensions | Sort-Object -Unique)) {
                    $element = $manifest.CreateElement('uap', 'FileType', 'http://schemas.microsoft.com/appx/manifest/uap/windows10')
                    $element.InnerText = ".$extension"
                    $fileTypes.AppendChild($element) | Out-Null
                }
            }
            $manifest.Save((Join-Path $staging 'AppxManifest.xml'))
            if ($hostWindows) {
            Add-Type -AssemblyName System.Drawing
            $icon = [Drawing.Image]::FromFile($menuIconPath)
            $storeIcon = [Drawing.Image]::FromFile($iconPath)
            try {
                foreach ($asset in @(@('StoreLogo', 50), @('Square44x44Logo', 44), @('Square71x71Logo', 71), @('Square150x150Logo', 150), @('Square150x150Logo.scale-200', 300))) {
                    $bitmap = [Drawing.Bitmap]::new([int]$asset[1], [int]$asset[1])
                    $graphics = [Drawing.Graphics]::FromImage($bitmap)
                    try {
                        $graphics.Clear([Drawing.Color]::Transparent)
                        $graphics.InterpolationMode = [Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
                        $source = if ($asset[0] -eq 'StoreLogo') { $storeIcon } else { $icon }
                        $graphics.DrawImage($source, 0, 0, [int]$asset[1], [int]$asset[1])
                        $bitmap.Save((Join-Path $assetDirectory ($asset[0] + '.png')), [Drawing.Imaging.ImageFormat]::Png)
                    } finally { $graphics.Dispose(); $bitmap.Dispose() }
                }
            } finally { $storeIcon.Dispose(); $icon.Dispose() }
            } else {
                foreach ($asset in @(@('StoreLogo', 50), @('Square44x44Logo', 44), @('Square71x71Logo', 71), @('Square150x150Logo', 150), @('Square150x150Logo.scale-200', 300))) {
                    $size = "$($asset[1])x$($asset[1])!"
                    $source = if ($asset[0] -eq 'StoreLogo') { $iconPath } else { $menuIconPath }
                    & magick $source -resize $size (Join-Path $assetDirectory ($asset[0] + '.png'))
                    if ($LASTEXITCODE -ne 0) { throw "MSIX icon generation failed: $($asset[0])" }
                }
            }
            $package = Join-Path $project "dist/$($app.Id)_${Version}_$architecture.msix"
            Write-Host ('Packing MSIX | output={0}' -f $package)
            if ($hostWindows) {
                & (Join-Path $WindowsSdkBin 'makeappx.exe') pack /d $staging /p $package /o
            } else {
                if (Test-Path -LiteralPath $package) { Remove-Item -LiteralPath $package -Force }
                & makemsix pack -d $staging -p $package
            }
            if ($LASTEXITCODE -ne 0) { throw 'MSIX packaging failed.' }
        } finally {
            try {
                $resolvedStaging = (Resolve-Path -LiteralPath $staging).ProviderPath
                if ($resolvedStaging -cne $staging -or (Get-Item -LiteralPath $staging).Attributes -band [IO.FileAttributes]::ReparsePoint) {
                    throw ('Unsafe MSIX staging path: {0}' -f $resolvedStaging)
                }
                Write-Host ('Removing temporary files | path={0}' -f $staging)
                Remove-Item -LiteralPath $resolvedStaging -Recurse -Force
            } catch {
                Write-Warning ($_ | Out-String)
            }
        }
            Write-Host "Built Windows MSIX at $package"
    }
    $distDirectory = Join-Path $project 'dist'
    $packagePattern = '^' + [regex]::Escape([string]$app.Id) + '_(\d+\.\d+\.\d+\.\d+)_(x64|arm64)\.msix$'
    foreach ($oldPackage in Get-ChildItem -LiteralPath $distDirectory -File) {
        if ($oldPackage.Name -match $packagePattern) {
            if ($Matches[2] -in $architectures -and [version]$Matches[1] -lt [version]$Version) {
                Remove-Item -LiteralPath $oldPackage.FullName -Force
            }
        }
    }
} finally {
    $env:GOOS = $previousOS
    $env:GOARCH = $previousArch
    $env:CGO_ENABLED = $previousCGO
    Pop-Location
    Write-Host ('Total elapsed | {0:g}' -f $buildTimer.Elapsed)
}
