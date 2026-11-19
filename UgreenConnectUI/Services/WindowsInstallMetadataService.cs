using Microsoft.Win32;

namespace UgreenConnect.Services;

public sealed class WindowsInstallMetadataService
{
    private const string RegistryPath = @"Software\UgreenConnect";

    public string ReadInstallVersion()
    {
        using var baseKey = RegistryKey.OpenBaseKey(RegistryHive.LocalMachine, RegistryView.Registry64);
        using var key = baseKey.OpenSubKey(RegistryPath, writable: false)
            ?? throw new InvalidOperationException("UgreenConnect install metadata was not found.");

        var value = key.GetValue("InstallVersion") as string;
        if (string.IsNullOrWhiteSpace(value))
        {
            throw new InvalidOperationException("UgreenConnect install version was not found.");
        }

        return value.Trim();
    }
}
