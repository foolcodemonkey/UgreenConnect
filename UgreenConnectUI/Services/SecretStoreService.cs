using System.Security.Cryptography;

namespace UgreenConnect.Services;

public sealed class SecretStoreService
{
    private const string SecretFileName = "mihomo-host-api-secret.dat";
    public const string SourceLocalStore = "LocalStore";
    public const string SourceNone = "None";

    public string LoadHostApiSecret()
    {
        var path = GetSecretFilePath();
        if (!File.Exists(path))
        {
            return string.Empty;
        }

        var encrypted = File.ReadAllBytes(path);
        var plain = ProtectedData.Unprotect(encrypted, null, DataProtectionScope.CurrentUser);
        return System.Text.Encoding.UTF8.GetString(plain);
    }

    public string GetSecretSource()
    {
        return File.Exists(GetSecretFilePath()) ? SourceLocalStore : SourceNone;
    }

    public void SaveHostApiSecret(string secret)
    {
        var path = GetSecretFilePath();
        Directory.CreateDirectory(Path.GetDirectoryName(path)!);
        var data = System.Text.Encoding.UTF8.GetBytes(secret.Trim());
        var encrypted = ProtectedData.Protect(data, null, DataProtectionScope.CurrentUser);
        File.WriteAllBytes(path, encrypted);
    }

    public void ResetLocalSecret()
    {
        var path = GetSecretFilePath();
        if (File.Exists(path))
        {
            File.Delete(path);
        }
    }

    private static string GetSecretFilePath()
    {
        var baseDir = Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "UgreenConnect");
        return Path.Combine(baseDir, SecretFileName);
    }
}

