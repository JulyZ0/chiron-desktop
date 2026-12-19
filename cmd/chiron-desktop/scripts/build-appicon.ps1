# Encode a multi-size ICO from one PNG. Container only: pixels come from the PNG.
# ASCII-only source on purpose (Windows PowerShell reads BOM-less files as ANSI).
param(
    [string]$Source = 'assets\appicon\appicon.png',
    [string]$Out = 'assets\appicon\appicon.ico'
)

$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing

$code = @'
using System;
using System.Collections.Generic;
using System.Drawing;
using System.Drawing.Drawing2D;
using System.Drawing.Imaging;
using System.IO;
using System.Runtime.InteropServices;

public static class IcoBuilder
{
    public static void Build(string source, string outPath, int[] sizes)
    {
        using (var src = Image.FromFile(source))
        {
            var blobs = new List<byte[]>();
            foreach (int size in sizes)
            {
                using (var bmp = new Bitmap(size, size, PixelFormat.Format32bppArgb))
                {
                    using (var g = Graphics.FromImage(bmp))
                    {
                        g.InterpolationMode = InterpolationMode.HighQualityBicubic;
                        g.PixelOffsetMode = PixelOffsetMode.HighQuality;
                        g.SmoothingMode = SmoothingMode.HighQuality;
                        g.CompositingQuality = CompositingQuality.HighQuality;
                        g.Clear(Color.Transparent);
                        g.DrawImage(src, 0, 0, size, size);
                    }

                    if (size >= 256)
                    {
                        using (var ms = new MemoryStream())
                        {
                            bmp.Save(ms, ImageFormat.Png);
                            blobs.Add(ms.ToArray());
                        }
                    }
                    else
                    {
                        blobs.Add(ToDib(bmp, size));
                    }
                }
            }

            using (var fs = new FileStream(outPath, FileMode.Create, FileAccess.Write))
            using (var bw = new BinaryWriter(fs))
            {
                bw.Write((ushort)0);
                bw.Write((ushort)1);
                bw.Write((ushort)blobs.Count);
                int offset = 6 + 16 * blobs.Count;
                for (int i = 0; i < blobs.Count; i++)
                {
                    int size = sizes[i];
                    byte dim = size >= 256 ? (byte)0 : (byte)size;
                    bw.Write(dim);
                    bw.Write(dim);
                    bw.Write((byte)0);
                    bw.Write((byte)0);
                    bw.Write((ushort)1);
                    bw.Write((ushort)32);
                    bw.Write((uint)blobs[i].Length);
                    bw.Write((uint)offset);
                    offset += blobs[i].Length;
                }
                foreach (byte[] blob in blobs) bw.Write(blob);
            }
        }
    }

    static byte[] ToDib(Bitmap bmp, int size)
    {
        int rowSize = size * 4;
        int maskRow = ((size + 31) / 32) * 4;
        byte[] xor = new byte[rowSize * size];
        byte[] and = new byte[maskRow * size];

        var rect = new Rectangle(0, 0, size, size);
        BitmapData data = bmp.LockBits(rect, ImageLockMode.ReadOnly, PixelFormat.Format32bppArgb);
        int stride = data.Stride;
        byte[] buffer = new byte[stride * size];
        Marshal.Copy(data.Scan0, buffer, 0, buffer.Length);
        bmp.UnlockBits(data);

        for (int y = 0; y < size; y++)
        {
            int srcRow = (size - 1 - y) * stride;
            int dstRow = y * rowSize;
            for (int x = 0; x < size; x++)
            {
                int s = srcRow + x * 4;
                int d = dstRow + x * 4;
                xor[d] = buffer[s];
                xor[d + 1] = buffer[s + 1];
                xor[d + 2] = buffer[s + 2];
                xor[d + 3] = buffer[s + 3];
                if (buffer[s + 3] == 0)
                {
                    int bi = y * maskRow + (x / 8);
                    and[bi] = (byte)(and[bi] | (0x80 >> (x % 8)));
                }
            }
        }

        using (var ms = new MemoryStream())
        using (var bw = new BinaryWriter(ms))
        {
            bw.Write((uint)40);
            bw.Write(size);
            bw.Write(size * 2);
            bw.Write((ushort)1);
            bw.Write((ushort)32);
            bw.Write((uint)0);
            bw.Write((uint)(xor.Length + and.Length));
            bw.Write(0);
            bw.Write(0);
            bw.Write((uint)0);
            bw.Write((uint)0);
            bw.Write(xor);
            bw.Write(and);
            bw.Flush();
            return ms.ToArray();
        }
    }
}
'@

Add-Type -TypeDefinition $code -ReferencedAssemblies System.Drawing

[IcoBuilder]::Build((Resolve-Path $Source).Path, (Join-Path (Get-Location) $Out), @(16, 24, 32, 48, 64, 128, 256))
$size = (Get-Item $Out).Length
Write-Host ("wrote {0} ({1} bytes)" -f $Out, $size)
