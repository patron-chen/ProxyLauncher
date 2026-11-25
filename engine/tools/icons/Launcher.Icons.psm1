$ErrorActionPreference = "Stop"

function Convert-PngToIco {
    param(
        [Parameter(Mandatory)][string]$PngPath,
        [Parameter(Mandatory)][string]$IcoPath,
        [ValidateNotNullOrEmpty()][ValidateRange(1, 256)][int[]]$Sizes = @(16, 32, 48, 64, 128, 256)
    )

    Add-Type -AssemblyName System.Drawing

    $sizes = @($Sizes | Sort-Object -Unique)
    $sourcePath = (Resolve-Path -LiteralPath $PngPath).Path
    $outputPath = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($IcoPath)
    $sourceImage = [System.Drawing.Image]::FromFile($sourcePath)
    $images = New-Object System.Collections.Generic.List[byte[]]

    try {
        foreach ($size in $sizes) {
            $bitmap = New-Object System.Drawing.Bitmap($size, $size, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
            $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
            $stream = New-Object System.IO.MemoryStream
            try {
                $graphics.Clear([System.Drawing.Color]::Transparent)
                $graphics.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
                $graphics.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
                $graphics.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality

                $scale = [Math]::Min($size / $sourceImage.Width, $size / $sourceImage.Height)
                $width = [int][Math]::Round($sourceImage.Width * $scale)
                $height = [int][Math]::Round($sourceImage.Height * $scale)
                $x = [int][Math]::Floor(($size - $width) / 2)
                $y = [int][Math]::Floor(($size - $height) / 2)
                $graphics.DrawImage($sourceImage, $x, $y, $width, $height)

                $bitmap.Save($stream, [System.Drawing.Imaging.ImageFormat]::Png)
                $images.Add($stream.ToArray())
            }
            finally {
                $stream.Dispose()
                $graphics.Dispose()
                $bitmap.Dispose()
            }
        }
    }
    finally {
        $sourceImage.Dispose()
    }

    $file = [System.IO.File]::Create($outputPath)
    $writer = New-Object System.IO.BinaryWriter($file)
    try {
        $writer.Write([UInt16]0)
        $writer.Write([UInt16]1)
        $writer.Write([UInt16]$images.Count)

        $offset = 6 + ($images.Count * 16)
        for ($i = 0; $i -lt $images.Count; $i++) {
            $size = $sizes[$i]
            $image = $images[$i]
            $dimension = if ($size -eq 256) { [Byte]0 } else { [Byte]$size }
            $writer.Write($dimension)
            $writer.Write($dimension)
            $writer.Write([Byte]0)
            $writer.Write([Byte]0)
            $writer.Write([UInt16]1)
            $writer.Write([UInt16]32)
            $writer.Write([UInt32]$image.Length)
            $writer.Write([UInt32]$offset)
            $offset += $image.Length
        }

        foreach ($image in $images) {
            $writer.Write($image)
        }
    }
    finally {
        $writer.Dispose()
        $file.Dispose()
    }
}

Export-ModuleMember -Function Convert-PngToIco
