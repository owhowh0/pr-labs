using System;
using System.Net;

namespace LanChat
{
    public static class Program
    {
        public static void Main(string[] args)
        {
            if (args.Length == 1 && args[0] == "--verify-vector")
            {
                VerifyCryptoVector();
                return;
            }

            if (args.Length < 3 || args.Length > 4)
            {
                Console.Error.WriteLine("Usage: LanChat <name> <port> <passphrase> [broadcast_ip]");
                Environment.Exit(1);
            }

            string name = args[0];
            if (!int.TryParse(args[1], out int port))
            {
                Console.Error.WriteLine($"Invalid port: {args[1]}");
                Environment.Exit(1);
            }
            string passphrase = args[2];

            IPAddress bcastIp = SocketHelper.DefaultBroadcastIp();
            if (args.Length == 4)
            {
                if (!IPAddress.TryParse(args[3], out bcastIp) ||
                    bcastIp.AddressFamily != System.Net.Sockets.AddressFamily.InterNetwork)
                {
                    Console.Error.WriteLine($"Invalid broadcast IPv4: {args[3]}");
                    Environment.Exit(1);
                }
            }

            string logPath = $"chat_{name}_{port}.log";
            Peer peer;
            try
            {
                peer = new Peer(name, port, passphrase, bcastIp, logPath);
            }
            catch (Exception ex)
            {
                Console.Error.WriteLine($"Error: {ex.Message}");
                Environment.Exit(1);
                return;
            }

            try
            {
                peer.Start();
            }
            catch (Exception ex)
            {
                Console.WriteLine($"* Error: {ex.Message}");
                Environment.Exit(1);
                return;
            }

            Console.WriteLine(
                $"* Joined as {name} on port {port} (broadcast {bcastIp}, unicast 0.0.0.0:{peer.LocalPort}, log: {logPath})"
            );

            // Leave Ctrl+C (SIGINT) untrapped so abrupt termination tests the 15s timeout without sending "leave".
            string line;
            while ((line = Console.ReadLine()) != null)
            {
                string trimmed = line.Trim();
                if (trimmed.Length == 0)
                {
                    continue;
                }

                if (trimmed.StartsWith("/", StringComparison.Ordinal))
                {
                    if (trimmed == "/quit")
                    {
                        peer.Quit();
                        return;
                    }
                    if (trimmed == "/users")
                    {
                        peer.PrintUsers();
                    }
                    else if (trimmed == "/msg" || trimmed.StartsWith("/msg ", StringComparison.Ordinal))
                    {
                        string rest = trimmed.Substring(4).Trim();
                        int idx = rest.IndexOfAny(new[] { ' ', '\t' });
                        if (idx <= 0)
                        {
                            Console.WriteLine("* Usage: /msg <name> <text>");
                            continue;
                        }
                        string to = rest.Substring(0, idx);
                        string text = rest.Substring(idx + 1).TrimStart(' ', '\t');
                        if (text.Length == 0)
                        {
                            Console.WriteLine("* Usage: /msg <name> <text>");
                            continue;
                        }
                        try
                        {
                            peer.SendPrivate(to, text);
                        }
                        catch (Exception ex)
                        {
                            Console.WriteLine($"* Error: {ex.Message}");
                        }
                    }
                    else
                    {
                        Console.WriteLine("* Commands: /msg <name> <text>, /users, /quit");
                    }
                    continue;
                }

                try
                {
                    peer.SendGeneral(line);
                }
                catch (Exception ex)
                {
                    Console.WriteLine($"* Error: {ex.Message}");
                }
            }

            peer.Quit();
        }

        private static void VerifyCryptoVector()
        {
            byte[] key = Crypto.DeriveKey("secret123");
            string keyHex = Convert.ToHexString(key).ToLowerInvariant();
            byte[] fixedNonce = Convert.FromHexString("000102030405060708090a0b");
            (string nonceB64, string dataB64) = Crypto.EncryptWithNonce(key, fixedNonce, "see you at five");
            string plain = Crypto.DecryptMsg(key, nonceB64, dataB64);

            if (keyHex != "f415b0e5774b79fdef58ba104e916ad339351b2163effdac11cd70cafe21ecf0" ||
                nonceB64 != "AAECAwQFBgcICQoL" ||
                dataB64 != "FydonDPb1psClV5aqGQ1Om1TESLW+jESNQfVNYCSzA==" ||
                plain != "see you at five")
            {
                Console.Error.WriteLine($"Vector mismatch: key={keyHex}, nonce={nonceB64}, data={dataB64}");
                Environment.Exit(1);
            }
            Console.WriteLine($"VECTOR_OK key={keyHex} nonce={nonceB64} data={dataB64}");
        }
    }
}
