using System.Security.Cryptography;
using System.Text;
using System.Text.Json;

namespace UgreenConnect.Services;

public sealed class SavedLoginStoreService
{
    private const string FileName = "saved-login.dat";

    public SavedLogin? Load()
    {
        try
        {
            var path = GetStoreFilePath();
            if (!File.Exists(path))
            {
                return null;
            }

            var encrypted = File.ReadAllBytes(path);
            var plain = ProtectedData.Unprotect(encrypted, null, DataProtectionScope.CurrentUser);
            var json = Encoding.UTF8.GetString(plain);
            return JsonSerializer.Deserialize<SavedLogin>(json);
        }
        catch
        {
            // 本地凭据损坏或不可用时，按未记住密码处理
            return null;
        }
    }

    public void Save(SavedLogin login)
    {
        if (login is null)
        {
            Clear();
            return;
        }

        var path = GetStoreFilePath();
        Directory.CreateDirectory(Path.GetDirectoryName(path)!);
        var json = JsonSerializer.Serialize(login);
        var data = Encoding.UTF8.GetBytes(json);
        var encrypted = ProtectedData.Protect(data, null, DataProtectionScope.CurrentUser);
        File.WriteAllBytes(path, encrypted);
    }

    public void Clear()
    {
        var path = GetStoreFilePath();
        if (File.Exists(path))
        {
            File.Delete(path);
        }
    }

    private static string GetStoreFilePath()
    {
        var baseDir = Path.Combine(
            Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),
            "UgreenConnect");
        return Path.Combine(baseDir, FileName);
    }
}

public sealed class SavedLogin
{
    public string Username { get; set; } = string.Empty;
    public string Password { get; set; } = string.Empty;
    public bool RememberPassword { get; set; }
}
