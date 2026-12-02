using System;
using System.Collections.Generic;
using System.ComponentModel;
using System.Net;
using System.Net.Sockets;
using System.Runtime.InteropServices;

public sealed class LabRoutes
{
    private const ushort AfInet = 2;
    private const uint NetworkManagementProtocol = 3;
    private const uint RouteLifetimeSeconds = 3600;

    [StructLayout(LayoutKind.Explicit, Size = 28)]
    private struct SocketAddress
    {
        [FieldOffset(0)] public ushort Family;
        [FieldOffset(4)] public uint IPv4;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct AddressPrefix
    {
        public SocketAddress Address;
        public byte Length;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct ForwardRow
    {
        public ulong InterfaceLuid;
        public uint InterfaceIndex;
        public AddressPrefix Destination;
        public SocketAddress NextHop;
        public byte SitePrefixLength;
        public uint ValidLifetime;
        public uint PreferredLifetime;
        public uint Metric;
        public uint Protocol;
        public byte Loopback;
        public byte AutoconfigureAddress;
        public byte Publish;
        public byte Immortal;
        public uint Age;
        public uint Origin;
    }

    [DllImport("iphlpapi.dll", ExactSpelling = true)]
    private static extern void InitializeIpForwardEntry(out ForwardRow row);

    [DllImport("iphlpapi.dll", ExactSpelling = true)]
    private static extern uint CreateIpForwardEntry2(ref ForwardRow row);

    [DllImport("iphlpapi.dll", ExactSpelling = true)]
    private static extern uint DeleteIpForwardEntry2(ref ForwardRow row);

    private readonly List<ForwardRow> rows = new List<ForwardRow>();

    public LabRoutes()
    {
        if (Marshal.SizeOf(typeof(ForwardRow)) != 104)
            throw new InvalidOperationException("Unexpected layout for MIB_IPFORWARD_ROW2.");
    }

    public int Count { get { return rows.Count; } }

    public void Add(string prefix, uint interfaceIndex)
    {
        var fields = prefix.Split('/');
        IPAddress address;
        byte length;
        if (fields.Length != 2 || !IPAddress.TryParse(fields[0], out address) ||
            address.AddressFamily != AddressFamily.InterNetwork ||
            !byte.TryParse(fields[1], out length) || length > 32)
            throw new ArgumentException("Expected an IPv4 CIDR prefix.", "prefix");

        ForwardRow row;
        InitializeIpForwardEntry(out row);
        row.InterfaceIndex = interfaceIndex;
        row.Destination.Address.Family = AfInet;
        row.Destination.Address.IPv4 = BitConverter.ToUInt32(address.GetAddressBytes(), 0);
        row.Destination.Length = length;
        row.NextHop.Family = AfInet;
        row.SitePrefixLength = length;
        row.ValidLifetime = RouteLifetimeSeconds;
        row.PreferredLifetime = RouteLifetimeSeconds;
        row.Metric = 0;
        row.Protocol = NetworkManagementProtocol;
        row.Loopback = 0;
        row.AutoconfigureAddress = 0;
        row.Publish = 0;
        row.Immortal = 0;

        uint error = CreateIpForwardEntry2(ref row);
        if (error != 0)
            throw new Win32Exception((int)error, "CreateIpForwardEntry2 failed for " + prefix + ": " + error);
        rows.Add(row);
    }

    public void RemoveAll()
    {
        var errors = new List<Exception>();
        for (int i = rows.Count - 1; i >= 0; i--)
        {
            var row = rows[i];
            uint error = DeleteIpForwardEntry2(ref row);
            if (error == 0)
                rows.RemoveAt(i);
            else
                errors.Add(new Win32Exception((int)error));
        }
        if (errors.Count != 0)
            throw new AggregateException("Some test routes could not be removed.", errors);
    }
}
