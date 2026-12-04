using System;
using System.Security.Cryptography;
using System.Text;

namespace LanChat
{
    public static class Crypto
    {
        public const string KdfSalt = "lan-chat-lab3";
        public const int KdfIterations = 100_000;
        public const int AesKeySize = 32;
        public const int NonceSize = 12;
        public const int TagSize = 16;

        private static readonly UTF8Encoding StrictUtf8 = new UTF8Encoding(false, true);

        // Derives a 32-byte AES-256 key from the shared passphrase using PBKDF2-SHA256.
        public static byte[] DeriveKey(string passphrase)
        {
            return Rfc2898DeriveBytes.Pbkdf2(
                Encoding.UTF8.GetBytes(passphrase),
                Encoding.UTF8.GetBytes(KdfSalt),
                KdfIterations,
                HashAlgorithmName.SHA256,
                AesKeySize
            );
        }

        // Encrypts plaintext with AES-256-GCM using a fresh random 12-byte nonce.
        public static (string NonceB64, string DataB64) EncryptMsg(byte[] key, string plaintext)
        {
            byte[] nonce = new byte[NonceSize];
            RandomNumberGenerator.Fill(nonce);
            return EncryptWithNonce(key, nonce, plaintext);
        }

        public static (string NonceB64, string DataB64) EncryptWithNonce(byte[] key, byte[] nonce, string plaintext)
        {
            if (nonce.Length != NonceSize)
            {
                throw new ArgumentException("Invalid nonce size", nameof(nonce));
            }

            byte[] plainBytes = Encoding.UTF8.GetBytes(plaintext);
            byte[] cipherAndTag = new byte[plainBytes.Length + TagSize];

            using (AesGcm aes = new AesGcm(key, TagSize))
            {
                aes.Encrypt(
                    nonce,
                    plainBytes,
                    cipherAndTag.AsSpan(0, plainBytes.Length),
                    cipherAndTag.AsSpan(plainBytes.Length, TagSize)
                );
            }

            return (Convert.ToBase64String(nonce), Convert.ToBase64String(cipherAndTag));
        }

        // Authenticates and decrypts Base64 nonce + (ciphertext || 16B tag) produced by EncryptMsg.
        public static string DecryptMsg(byte[] key, string nonceB64, string dataB64)
        {
            byte[] nonce = Convert.FromBase64String(nonceB64);
            byte[] sealedBytes = Convert.FromBase64String(dataB64);
            if (nonce.Length != NonceSize || sealedBytes.Length < TagSize)
            {
                throw new CryptographicException("Invalid nonce or ciphertext length");
            }

            int cipherLen = sealedBytes.Length - TagSize;
            byte[] plainBytes = new byte[cipherLen];

            using (AesGcm aes = new AesGcm(key, TagSize))
            {
                aes.Decrypt(
                    nonce,
                    sealedBytes.AsSpan(0, cipherLen),
                    sealedBytes.AsSpan(cipherLen, TagSize),
                    plainBytes
                );
            }

            return StrictUtf8.GetString(plainBytes);
        }
    }
}
