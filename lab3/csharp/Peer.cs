using System;
using System.Collections.Generic;
using System.IO;
using System.Net;
using System.Net.Sockets;
using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;
using System.Threading;

namespace LanChat
{
    public class Message
    {
        [JsonPropertyName("type")]
        public string Type { get; set; }

        [JsonPropertyName("id")]
        public string Id { get; set; }

        [JsonPropertyName("from")]
        public string From { get; set; }

        [JsonPropertyName("to")]
        public string To { get; set; }

        [JsonPropertyName("text")]
        public string Text { get; set; }

        [JsonPropertyName("nonce")]
        public string Nonce { get; set; }

        [JsonPropertyName("data")]
        public string Data { get; set; }
    }

    public class RemotePeer
    {
        public string Id { get; set; }
        public IPEndPoint Addr { get; set; }
        public long LastSeenMs { get; set; }
    }

    public class Peer
    {
        public const int MaxTextChars = 500;
        public const int MaxPacketLen = 4096;

        private static readonly UTF8Encoding StrictUtf8 = new UTF8Encoding(false, true);
        private static readonly JsonSerializerOptions JsonOpts = new JsonSerializerOptions
        {
            DefaultIgnoreCondition = JsonIgnoreCondition.WhenWritingNull
        };

        private readonly string _name;
        private readonly string _id;
        private readonly byte[] _key;
        private readonly IPEndPoint _bcastAddr;
        private readonly Socket _bcastSock;
        private readonly Socket _peerSock;
        private readonly TextWriter _out;
        private readonly StreamWriter _logWriter;

        private readonly object _outLock = new object();
        private readonly object _logLock = new object();
        private readonly object _peersLock = new object();

        private readonly Dictionary<string, RemotePeer> _peers = new Dictionary<string, RemotePeer>();
        private bool _joined;
        private bool _taken;
        private bool _closed;

        private readonly int _joinWaitMs = 300;
        private readonly long _heartbeatMs = 5000;
        private readonly long _peerTimeoutMs = 15000;
        private readonly int _tickMs = 1000;

        private readonly ManualResetEventSlim _done = new ManualResetEventSlim(false);
        private readonly List<Thread> _threads = new List<Thread>();
        private StreamWriter _ownedLog;

        public Peer(string name, int port, string passphrase, IPAddress bcastIp, string logPath)
        {
            if (string.IsNullOrEmpty(name) || name.StartsWith("/") || ContainsWhitespace(name))
            {
                throw new ArgumentException("invalid name (must be non-empty, no spaces, not start with '/')");
            }
            if (port < 1 || port > 65535)
            {
                throw new ArgumentException("invalid port (must be 1..65535)");
            }
            if (string.IsNullOrEmpty(passphrase))
            {
                throw new ArgumentException("passphrase must not be empty");
            }

            bcastIp ??= SocketHelper.DefaultBroadcastIp();

            _name = name;
            byte[] rawId = new byte[4];
            RandomNumberGenerator.Fill(rawId);
            _id = Convert.ToHexString(rawId).ToLowerInvariant();
            _key = Crypto.DeriveKey(passphrase);
            _bcastAddr = new IPEndPoint(bcastIp, port);
            _out = Console.Out;

            _bcastSock = SocketHelper.OpenBroadcastSocket(port);
            try
            {
                _peerSock = SocketHelper.OpenPeerSocket(port);
            }
            catch
            {
                _bcastSock.Close();
                throw;
            }

            try
            {
                FileStream fs = new FileStream(logPath, FileMode.Append, FileAccess.Write, FileShare.ReadWrite);
                _ownedLog = new StreamWriter(fs, Encoding.UTF8) { AutoFlush = true };
                _logWriter = _ownedLog;
            }
            catch
            {
                _bcastSock.Close();
                _peerSock.Close();
                throw;
            }
        }

        public int LocalPort => ((IPEndPoint)_peerSock.LocalEndPoint).Port;

        public void Start()
        {
            Thread t1 = new Thread(() => ListenLoop(_bcastSock, true)) { IsBackground = true };
            Thread t2 = new Thread(() => ListenLoop(_peerSock, false)) { IsBackground = true };
            _threads.Add(t1);
            _threads.Add(t2);
            t1.Start();
            t2.Start();

            SendJson(new Message { Type = "join", Id = _id, From = _name }, _bcastAddr);
            Thread.Sleep(_joinWaitMs);

            bool taken;
            lock (_peersLock)
            {
                taken = _taken;
                if (!taken)
                {
                    _joined = true;
                }
            }
            if (taken)
            {
                Close();
                throw new InvalidOperationException($"name \"{_name}\" is already in use");
            }

            SendJson(new Message { Type = "alive", Id = _id, From = _name }, _bcastAddr);

            Thread hb = new Thread(HeartbeatLoop) { IsBackground = true };
            _threads.Add(hb);
            hb.Start();
        }

        public void SendGeneral(string text)
        {
            int count = CountRunes(text);
            if (count <= 0 || count > MaxTextChars)
            {
                throw new ArgumentException($"message must be 1..{MaxTextChars} characters (got {count})");
            }

            SendJson(new Message { Type = "general", Id = _id, From = _name, Text = text }, _bcastAddr);
            PrintLine($"[general] {_name}: {text}");
        }

        public void SendPrivate(string to, string text)
        {
            if (to == _name)
            {
                throw new ArgumentException("cannot send private message to yourself");
            }
            int count = CountRunes(text);
            if (count <= 0 || count > MaxTextChars)
            {
                throw new ArgumentException($"message must be 1..{MaxTextChars} characters (got {count})");
            }

            IPEndPoint targetAddr = null;
            lock (_peersLock)
            {
                if (_peers.TryGetValue(to, out RemotePeer peer))
                {
                    targetAddr = peer.Addr;
                }
            }
            if (targetAddr == null)
            {
                throw new InvalidOperationException($"user \"{to}\" is not online");
            }

            (string nonce, string data) = Crypto.EncryptMsg(_key, text);
            SendJson(new Message
            {
                Type = "private",
                Id = _id,
                From = _name,
                To = to,
                Nonce = nonce,
                Data = data
            }, targetAddr);
            PrintLine($"[private -> {to}] {_name}: {text}");
        }

        public void PrintUsers()
        {
            List<(string Name, string Addr)> items = new List<(string, string)>();
            lock (_peersLock)
            {
                foreach (KeyValuePair<string, RemotePeer> kv in _peers)
                {
                    items.Add((kv.Key, kv.Value.Addr.ToString()));
                }
            }

            items.Sort((a, b) => string.CompareOrdinal(a.Name, b.Name));
            if (items.Count == 0)
            {
                PrintLine("* No other users online.");
                return;
            }
            PrintLine($"* Online users ({items.Count}):");
            foreach ((string name, string addr) in items)
            {
                PrintLine($"  - {name} ({addr})");
            }
        }

        public void Quit()
        {
            bool wasJoined;
            lock (_peersLock)
            {
                wasJoined = _joined;
            }
            if (wasJoined)
            {
                try
                {
                    SendJson(new Message { Type = "leave", Id = _id, From = _name }, _bcastAddr);
                }
                catch
                {
                    // Ignore socket errors during shutdown.
                }
            }
            Close();
        }

        public void Close()
        {
            lock (_peersLock)
            {
                if (_closed)
                {
                    return;
                }
                _closed = true;
            }

            _done.Set();
            try { _bcastSock.Close(); } catch { }
            try { _peerSock.Close(); } catch { }

            foreach (Thread t in _threads)
            {
                if (t != Thread.CurrentThread)
                {
                    t.Join(1000);
                }
            }

            lock (_logLock)
            {
                if (_ownedLog != null)
                {
                    _ownedLog.Close();
                    _ownedLog = null;
                }
            }
        }

        private void SendJson(Message msg, IPEndPoint dst)
        {
            byte[] raw = JsonSerializer.SerializeToUtf8Bytes(msg, JsonOpts);
            _peerSock.SendTo(raw, dst);
            WriteLog("SEND", dst, msg.Type, raw.Length);
        }

        private void ListenLoop(Socket sock, bool isBcast)
        {
            byte[] buf = new byte[65535];
            while (!_done.IsSet)
            {
                EndPoint remote = new IPEndPoint(IPAddress.Any, 0);
                int n;
                try
                {
                    n = sock.ReceiveFrom(buf, ref remote);
                }
                catch (ObjectDisposedException)
                {
                    return;
                }
                catch (SocketException)
                {
                    if (_done.IsSet)
                    {
                        return;
                    }
                    continue;
                }

                if (remote is IPEndPoint src)
                {
                    HandlePacket(buf.AsSpan(0, n), src, isBcast);
                }
            }
        }

        private void HandlePacket(ReadOnlySpan<byte> raw, IPEndPoint src, bool isBcast)
        {
            if (raw.Length == 0 || raw.Length > MaxPacketLen)
            {
                WriteLog("DROP", src, "bad_size", raw.Length);
                return;
            }

            Message msg;
            try
            {
                string jsonStr = StrictUtf8.GetString(raw);
                msg = JsonSerializer.Deserialize<Message>(jsonStr);
            }
            catch
            {
                WriteLog("DROP", src, "bad_json", raw.Length);
                return;
            }

            if (msg == null ||
                string.IsNullOrEmpty(msg.Type) ||
                string.IsNullOrEmpty(msg.Id) ||
                string.IsNullOrEmpty(msg.From) ||
                msg.From.StartsWith("/") ||
                ContainsWhitespace(msg.From))
            {
                WriteLog("DROP", src, "bad_header", raw.Length);
                return;
            }

            if (isBcast)
            {
                if (msg.Type == "here" || msg.Type == "taken" || msg.Type == "private")
                {
                    WriteLog("DROP", src, "wrong_socket", raw.Length);
                    return;
                }
                if (msg.Type != "join" && msg.Type != "alive" && msg.Type != "leave" && msg.Type != "general")
                {
                    WriteLog("DROP", src, "unknown_type", raw.Length);
                    return;
                }
            }
            else
            {
                if (msg.Type == "join" || msg.Type == "alive" || msg.Type == "leave" || msg.Type == "general")
                {
                    WriteLog("DROP", src, "wrong_socket", raw.Length);
                    return;
                }
                if (msg.Type != "here" && msg.Type != "taken" && msg.Type != "private")
                {
                    WriteLog("DROP", src, "unknown_type", raw.Length);
                    return;
                }
            }

            switch (msg.Type)
            {
                case "general":
                {
                    int textLen = CountRunes(msg.Text);
                    if (textLen <= 0 || textLen > MaxTextChars)
                    {
                        WriteLog("DROP", src, "bad_length", raw.Length);
                        return;
                    }
                    WriteLog("RECV", src, "general", raw.Length);
                    if (msg.Id == _id)
                    {
                        return;
                    }
                    PrintLine($"[general] {msg.From}: {msg.Text}");
                    break;
                }

                case "private":
                {
                    if (!string.IsNullOrEmpty(msg.To) && msg.To != _name)
                    {
                        WriteLog("DROP", src, "wrong_recipient", raw.Length);
                        return;
                    }
                    if (string.IsNullOrEmpty(msg.Nonce) || string.IsNullOrEmpty(msg.Data))
                    {
                        WriteLog("DROP", src, "decrypt_failed", raw.Length);
                        return;
                    }
                    string plain;
                    try
                    {
                        plain = Crypto.DecryptMsg(_key, msg.Nonce, msg.Data);
                    }
                    catch
                    {
                        WriteLog("DROP", src, "decrypt_failed", raw.Length);
                        return;
                    }
                    int textLen = CountRunes(plain);
                    if (textLen <= 0 || textLen > MaxTextChars)
                    {
                        WriteLog("DROP", src, "bad_length", raw.Length);
                        return;
                    }
                    WriteLog("RECV", src, "private", raw.Length);
                    if (msg.Id == _id)
                    {
                        return;
                    }
                    PrintLine($"[private] {msg.From}: {plain}");
                    break;
                }

                case "join":
                {
                    WriteLog("RECV", src, "join", raw.Length);
                    if (msg.Id == _id)
                    {
                        return;
                    }

                    bool sendTaken = false;
                    bool joinedNow = false;
                    bool replyHere = false;
                    long nowMs = Environment.TickCount64;

                    lock (_peersLock)
                    {
                        if (msg.From == _name)
                        {
                            if (_joined || string.CompareOrdinal(_id, msg.Id) < 0)
                            {
                                sendTaken = true;
                            }
                            else
                            {
                                _taken = true;
                            }
                        }
                        else
                        {
                            if (!_peers.TryGetValue(msg.From, out RemotePeer existing))
                            {
                                _peers[msg.From] = new RemotePeer { Id = msg.Id, Addr = src, LastSeenMs = nowMs };
                                joinedNow = _joined;
                            }
                            else if (existing.Id == msg.Id)
                            {
                                existing.Addr = src;
                                existing.LastSeenMs = nowMs;
                            }
                            else
                            {
                                return;
                            }
                            replyHere = _joined;
                        }
                    }

                    if (sendTaken)
                    {
                        SendJson(new Message { Type = "taken", Id = _id, From = _name }, src);
                        return;
                    }
                    if (joinedNow)
                    {
                        PrintLine($"* {msg.From} joined the chat");
                    }
                    if (replyHere)
                    {
                        SendJson(new Message { Type = "here", Id = _id, From = _name }, src);
                    }
                    break;
                }

                case "taken":
                {
                    WriteLog("RECV", src, "taken", raw.Length);
                    lock (_peersLock)
                    {
                        if (!_joined && msg.From == _name)
                        {
                            _taken = true;
                        }
                    }
                    break;
                }

                case "here":
                {
                    WriteLog("RECV", src, "here", raw.Length);
                    if (msg.Id == _id)
                    {
                        return;
                    }
                    long nowMs = Environment.TickCount64;
                    lock (_peersLock)
                    {
                        if (msg.From == _name)
                        {
                            if (!_joined)
                            {
                                _taken = true;
                            }
                            return;
                        }
                        if (!_peers.TryGetValue(msg.From, out RemotePeer existing))
                        {
                            _peers[msg.From] = new RemotePeer { Id = msg.Id, Addr = src, LastSeenMs = nowMs };
                        }
                        else if (existing.Id == msg.Id)
                        {
                            existing.Addr = src;
                            existing.LastSeenMs = nowMs;
                        }
                    }
                    break;
                }

                case "alive":
                {
                    WriteLog("RECV", src, "alive", raw.Length);
                    if (msg.Id == _id)
                    {
                        return;
                    }

                    bool joinedNow = false;
                    long nowMs = Environment.TickCount64;
                    lock (_peersLock)
                    {
                        if (msg.From == _name)
                        {
                            if (!_joined)
                            {
                                _taken = true;
                            }
                            return;
                        }
                        if (!_peers.TryGetValue(msg.From, out RemotePeer existing))
                        {
                            _peers[msg.From] = new RemotePeer { Id = msg.Id, Addr = src, LastSeenMs = nowMs };
                            joinedNow = _joined;
                        }
                        else if (existing.Id == msg.Id)
                        {
                            existing.Addr = src;
                            existing.LastSeenMs = nowMs;
                        }
                    }

                    if (joinedNow)
                    {
                        PrintLine($"* {msg.From} joined the chat");
                    }
                    break;
                }

                case "leave":
                {
                    WriteLog("RECV", src, "leave", raw.Length);
                    bool leftNow = false;
                    lock (_peersLock)
                    {
                        if (_peers.TryGetValue(msg.From, out RemotePeer existing) && existing.Id == msg.Id)
                        {
                            _peers.Remove(msg.From);
                            leftNow = true;
                        }
                    }
                    if (leftNow)
                    {
                        PrintLine($"* {msg.From} left the chat");
                    }
                    break;
                }
            }
        }

        private void HeartbeatLoop()
        {
            long lastAliveMs = Environment.TickCount64;
            while (!_done.Wait(_tickMs))
            {
                long nowMs = Environment.TickCount64;
                if (nowMs - lastAliveMs >= _heartbeatMs)
                {
                    lastAliveMs = nowMs;
                    try
                    {
                        SendJson(new Message { Type = "alive", Id = _id, From = _name }, _bcastAddr);
                    }
                    catch
                    {
                        // Ignore transient send failures on heartbeat.
                    }
                }

                List<string> expired = new List<string>();
                lock (_peersLock)
                {
                    foreach (KeyValuePair<string, RemotePeer> kv in _peers)
                    {
                        if (nowMs - kv.Value.LastSeenMs > _peerTimeoutMs)
                        {
                            expired.Add(kv.Key);
                        }
                    }
                    foreach (string name in expired)
                    {
                        _peers.Remove(name);
                    }
                }

                expired.Sort(StringComparer.Ordinal);
                foreach (string name in expired)
                {
                    PrintLine($"* {name} left the chat");
                }
            }
        }

        private void PrintLine(string line)
        {
            lock (_outLock)
            {
                _out.WriteLine(line);
                _out.Flush();
            }
        }

        private void WriteLog(string action, IPEndPoint addr, string kind, int size)
        {
            lock (_logLock)
            {
                if (_ownedLog == null)
                {
                    return;
                }
                string ep = addr != null ? addr.ToString() : "unknown";
                string ts = DateTime.Now.ToString("yyyy-MM-dd HH:mm:ss.fff");
                _ownedLog.WriteLine($"{ts} | {action} | {ep} | {kind} | {size}B");
            }
        }

        private static bool ContainsWhitespace(string s)
        {
            foreach (char c in s)
            {
                if (c == ' ' || c == '\t' || c == '\r' || c == '\n')
                {
                    return true;
                }
            }
            return false;
        }

        private static int CountRunes(string s)
        {
            if (s == null)
            {
                return -1;
            }
            int count = 0;
            for (int i = 0; i < s.Length;)
            {
                if (!Rune.TryGetRuneAt(s, i, out Rune r))
                {
                    return -1;
                }
                count++;
                i += r.Utf16SequenceLength;
            }
            return count;
        }
    }
}
