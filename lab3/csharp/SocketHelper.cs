using System;
using System.Net;
using System.Net.NetworkInformation;
using System.Net.Sockets;

namespace LanChat
{
    public static class SocketHelper
    {
        // Creates a raw UDP socket bound to 0.0.0.0:<port> with port-reuse options
        // so multiple peers on the same computer all receive every broadcast datagram.
        public static Socket OpenBroadcastSocket(int port)
        {
            Socket sock = new Socket(AddressFamily.InterNetwork, SocketType.Dgram, ProtocolType.Udp);
            try
            {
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

        // Creates a raw UDP socket bound to 0.0.0.0:0 (OS ephemeral port) with SO_BROADCAST enabled.
        // Every peer sends all packets from this socket and receives unicast replies / private messages on it.
        public static Socket OpenPeerSocket()
        {
            Socket sock = new Socket(AddressFamily.InterNetwork, SocketType.Dgram, ProtocolType.Udp);
            try
            {
                sock.SetSocketOption(SocketOptionLevel.Socket, SocketOptionName.Broadcast, true);
                sock.Bind(new IPEndPoint(IPAddress.Any, 0));
                return sock;
            }
            catch
            {
                sock.Close();
                throw;
            }
        }

        // Detects the directed subnet broadcast IP of the first active non-virtual IPv4 LAN interface
        // (e.g., 192.168.43.255 on a phone hotspot without internet), falling back to 255.255.255.255.
        public static IPAddress DefaultBroadcastIp()
        {
            string[] virtualPrefixes = { "docker", "br-", "veth", "virbr", "tun", "tap" };
            try
            {
                foreach (NetworkInterface ni in NetworkInterface.GetAllNetworkInterfaces())
                {
                    if (ni.OperationalStatus != OperationalStatus.Up ||
                        ni.NetworkInterfaceType == NetworkInterfaceType.Loopback)
                    {
                        continue;
                    }

                    bool isVirtual = false;
                    foreach (string prefix in virtualPrefixes)
                    {
                        if (ni.Name.StartsWith(prefix, StringComparison.Ordinal))
                        {
                            isVirtual = true;
                            break;
                        }
                    }
                    if (isVirtual)
                    {
                        continue;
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
                        return new IPAddress(brdBytes);
                    }
                }
            }
            catch
            {
                // Fall back to limited broadcast if interface enumeration is restricted.
            }

            return IPAddress.Broadcast;
        }
    }
}
