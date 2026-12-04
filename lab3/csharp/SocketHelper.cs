using System;
using System.Net;
using System.Net.NetworkInformation;
using System.Net.Sockets;

namespace LanChat
{
    public static class SocketHelper
    {
        // Prevents Windows UDP sockets from throwing SocketException (10054) on ICMP Port Unreachable.
        private static void DisableUdpConnReset(Socket sock)
        {
            if (OperatingSystem.IsWindows())
            {
                try
                {
                    const int SIO_UDP_CONNRESET = -1744830452;
                    sock.IOControl((IOControlCode)SIO_UDP_CONNRESET, new byte[] { 0, 0, 0, 0 }, null);
                }
                catch
                {
                    // Ignore if unsupported.
                }
            }
        }

        // Creates a raw UDP socket bound to 0.0.0.0:<port> with port-reuse options
        // so multiple peers on the same computer all receive every broadcast datagram.
        public static Socket OpenBroadcastSocket(int port)
        {
            Socket sock = new Socket(AddressFamily.InterNetwork, SocketType.Dgram, ProtocolType.Udp);
            try
            {
                DisableUdpConnReset(sock);
                sock.SetSocketOption(SocketOptionLevel.Socket, SocketOptionName.ReuseAddress, true);
                if (OperatingSystem.IsLinux())
                {
                    sock.SetRawSocketOption(1, 15, BitConverter.GetBytes(1)); // SOL_SOCKET=1, SO_REUSEPORT=15
                }
                else if (OperatingSystem.IsMacOS() || OperatingSystem.IsFreeBSD())
                {
                    sock.SetRawSocketOption(0xffff, 0x0200, BitConverter.GetBytes(1)); // SOL_SOCKET, SO_REUSEPORT
                }
                sock.Bind(new IPEndPoint(IPAddress.Any, port));
                return sock;
            }
            catch
            {
                sock.Close();
                throw;
            }
        }

        // Creates a raw UDP socket bound to an exclusive predictable port in [basePort+1..basePort+20]
        // (falling back to 0.0.0.0:0) with SO_BROADCAST enabled so firewall rules like "9000-9020/udp" cover both sockets.
        public static Socket OpenPeerSocket(int basePort)
        {
            Socket sock = new Socket(AddressFamily.InterNetwork, SocketType.Dgram, ProtocolType.Udp);
            try
            {
                DisableUdpConnReset(sock);
                sock.SetSocketOption(SocketOptionLevel.Socket, SocketOptionName.Broadcast, true);

                bool bound = false;
                if (basePort > 0 && basePort <= 65514)
                {
                    for (int p = basePort + 1; p <= basePort + 20; p++)
                    {
                        try
                        {
                            sock.Bind(new IPEndPoint(IPAddress.Any, p));
                            bound = true;
                            break;
                        }
                        catch (SocketException)
                        {
                            // Try next port in range.
                        }
                    }
                }
                if (!bound)
                {
                    sock.Bind(new IPEndPoint(IPAddress.Any, 0));
                }
                return sock;
            }
            catch
            {
                sock.Close();
                throw;
            }
        }

        // Detects the directed subnet broadcast IP of the active default-route LAN interface
        // (falling back to the first active non-virtual IPv4 interface, then 255.255.255.255).
        public static IPAddress DefaultBroadcastIp()
        {
            IPAddress preferredIp = null;
            try
            {
                using (Socket probe = new Socket(AddressFamily.InterNetwork, SocketType.Dgram, ProtocolType.Udp))
                {
                    probe.Connect("8.8.8.8", 80);
                    if (probe.LocalEndPoint is IPEndPoint ep)
                    {
                        preferredIp = ep.Address;
                    }
                }
            }
            catch
            {
                // Hotspot or isolated LAN without internet gateway.
            }

            string[] virtualMarkers =
            {
                "virtual", "vmware", "vbox", "hyper-v", "wsl", "veth",
                "docker", "br-", "virbr", "tailscale", "tun", "tap", "radmin", "hamachi"
            };

            IPAddress fallback = null;
            try
            {
                foreach (NetworkInterface ni in NetworkInterface.GetAllNetworkInterfaces())
                {
                    if (ni.OperationalStatus != OperationalStatus.Up ||
                        ni.NetworkInterfaceType == NetworkInterfaceType.Loopback)
                    {
                        continue;
                    }

                    string label = $"{ni.Name} {ni.Description}".ToLowerInvariant();
                    bool isVirtual = false;
                    foreach (string marker in virtualMarkers)
                    {
                        if (label.Contains(marker, StringComparison.Ordinal))
                        {
                            isVirtual = true;
                            break;
                        }
                    }

                    foreach (UnicastIPAddressInformation addr in ni.GetIPProperties().UnicastAddresses)
                    {
                        if (addr.Address.AddressFamily != AddressFamily.InterNetwork || addr.IPv4Mask == null)
                        {
                            continue;
                        }

                        byte[] ipBytes = addr.Address.GetAddressBytes();
                        byte[] maskBytes = addr.IPv4Mask.GetAddressBytes();
                        byte[] brdBytes = new byte[4];
                        for (int i = 0; i < 4; i++)
                        {
                            brdBytes[i] = (byte)(ipBytes[i] | ~maskBytes[i]);
                        }
                        IPAddress brd = new IPAddress(brdBytes);

                        if (preferredIp != null && addr.Address.Equals(preferredIp))
                        {
                            return brd;
                        }
                        if (!isVirtual && fallback == null)
                        {
                            fallback = brd;
                        }
                    }
                }
            }
            catch
            {
                // Fall back to limited broadcast if interface enumeration is restricted.
            }

            return fallback ?? IPAddress.Broadcast;
        }
    }
}
