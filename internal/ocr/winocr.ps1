# Texterkennung mit der in Windows eingebauten OCR (Windows.Media.Ocr).
# Der Dienst startet dieses Skript einmal und schickt je Seite eine Zeile
# JSON auf die Standardeingabe: {"id":1,"path":"C:\\...\\p.jpg","rotate":180}
# Antwort je Zeile: {"id":1,"words":[["Text",x,y,w,h],...],"angle":0.3}
# oder {"id":1,"error":"..."}.
param([string]$Language = 'de-DE')

$ErrorActionPreference = 'Stop'
[Console]::InputEncoding = New-Object System.Text.UTF8Encoding $false
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false

Add-Type -AssemblyName System.Runtime.WindowsRuntime
$null = [Windows.Media.Ocr.OcrEngine, Windows.Foundation, ContentType = WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapDecoder, Windows.Foundation, ContentType = WindowsRuntime]
$null = [Windows.Graphics.Imaging.SoftwareBitmap, Windows.Foundation, ContentType = WindowsRuntime]
$null = [Windows.Storage.StorageFile, Windows.Storage, ContentType = WindowsRuntime]
$null = [Windows.Storage.Streams.IRandomAccessStream, Windows.Storage.Streams, ContentType = WindowsRuntime]
$null = [Windows.Globalization.Language, Windows.Foundation, ContentType = WindowsRuntime]

$asTask = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
    $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and
    $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1'
} | Select-Object -First 1

function Await($operation, [Type]$resultType) {
    $task = $asTask.MakeGenericMethod($resultType).Invoke($null, @($operation))
    $task.Wait()
    $task.Result
}

$engine = $null
try {
    $engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromLanguage((New-Object Windows.Globalization.Language $Language))
} catch { }
if ($null -eq $engine) {
    $engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages()
}
if ($null -eq $engine) {
    [Console]::Out.WriteLine('{"ready":false,"error":"keine OCR-Sprache installiert"}')
    exit 1
}
[Console]::Out.WriteLine((@{ ready = $true; language = $engine.RecognizerLanguage.LanguageTag; maxDimension = [Windows.Media.Ocr.OcrEngine]::MaxImageDimension } | ConvertTo-Json -Compress))

$rotations = @{
    0   = [Windows.Graphics.Imaging.BitmapRotation]::None
    90  = [Windows.Graphics.Imaging.BitmapRotation]::Clockwise90Degrees
    180 = [Windows.Graphics.Imaging.BitmapRotation]::Clockwise180Degrees
    270 = [Windows.Graphics.Imaging.BitmapRotation]::Clockwise270Degrees
}

while ($null -ne ($line = [Console]::In.ReadLine())) {
    if ($line.Trim() -eq '') { continue }
    $id = 0
    try {
        $req = $line | ConvertFrom-Json
        $id = $req.id
        $file = Await ([Windows.Storage.StorageFile]::GetFileFromPathAsync($req.path)) ([Windows.Storage.StorageFile])
        $stream = Await ($file.OpenAsync([Windows.Storage.FileAccessMode]::Read)) ([Windows.Storage.Streams.IRandomAccessStream])
        try {
            $decoder = Await ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
            $transform = New-Object Windows.Graphics.Imaging.BitmapTransform
            $transform.Rotation = $rotations[[int]$req.rotate]
            $bitmap = Await ($decoder.GetSoftwareBitmapAsync(
                    [Windows.Graphics.Imaging.BitmapPixelFormat]::Bgra8,
                    [Windows.Graphics.Imaging.BitmapAlphaMode]::Premultiplied,
                    $transform,
                    [Windows.Graphics.Imaging.ExifOrientationMode]::IgnoreExifOrientation,
                    [Windows.Graphics.Imaging.ColorManagementMode]::DoNotColorManage)) ([Windows.Graphics.Imaging.SoftwareBitmap])
            $result = Await ($engine.RecognizeAsync($bitmap)) ([Windows.Media.Ocr.OcrResult])
            $bitmap.Dispose()
        } finally {
            $stream.Dispose()
        }
        $words = New-Object System.Collections.ArrayList
        foreach ($l in $result.Lines) {
            foreach ($w in $l.Words) {
                $r = $w.BoundingRect
                $null = $words.Add(@($w.Text, [math]::Round($r.X, 1), [math]::Round($r.Y, 1), [math]::Round($r.Width, 1), [math]::Round($r.Height, 1)))
            }
        }
        $angle = 0
        if ($null -ne $result.TextAngle) { $angle = [math]::Round([double]$result.TextAngle, 2) }
        [Console]::Out.WriteLine((@{ id = $id; words = $words.ToArray(); angle = $angle } | ConvertTo-Json -Compress -Depth 4))
    } catch {
        [Console]::Out.WriteLine((@{ id = $id; error = $_.Exception.Message } | ConvertTo-Json -Compress))
    }
}
