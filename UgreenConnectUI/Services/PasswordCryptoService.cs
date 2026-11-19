using System.Security.Cryptography;
using System.Text;

namespace UgreenConnect.Services;

public sealed class PasswordCryptoService
{
    private const string RsaPublicKeyPem = """
-----BEGIN PUBLIC KEY-----
MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQC0e4Fwtz9ccqdW/Kp7HQsCcd17
bxH0aTW1Ed3c9OgUv3j0MtNBflX5uB+tSiiKFr1uPIf7vvIw7FlgrInS6bBlym3w
Q462OFjLsCvpPw6lz9AoK5wI3m0WxJfvrkQe2YZ2VYE4jFi82SK1sd7N1R7CjjSB
R2qMBcpKX6Q3leJYOwIDAQAB
-----END PUBLIC KEY-----
""";

    public bool CanEncrypt => true;

    public string EncryptOrPlain(string plain)
    {
        if (string.IsNullOrEmpty(plain))
        {
            return plain;
        }

        if (!CanEncrypt)
        {
            return plain;
        }

        return Encrypt(plain);
    }

    public string Encrypt(string plain)
    {
        using var rsa = RSA.Create();
        rsa.ImportFromPem(RsaPublicKeyPem);
        var bytes = Encoding.UTF8.GetBytes(plain);
        var encrypted = rsa.Encrypt(bytes, RSAEncryptionPadding.Pkcs1);
        return Convert.ToBase64String(encrypted);
    }
}
