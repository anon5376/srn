using System.Globalization;
using System.Text.Json;

namespace SrnBrowser.Core;

public sealed record WalletTransfer(string From, string To, string Atoms, string RequestID)
{
    public static WalletTransfer Parse(string value)
    {
        var fields = value.Split('/');
        if (fields.Length != 4 || !BridgeHandshake.IsHex(fields[3], 32) || !BridgeHandshake.IsHex(fields[0], 64) || !BridgeHandshake.IsHex(fields[1], 64)
            || !ulong.TryParse(fields[2], NumberStyles.None, CultureInfo.InvariantCulture, out var atoms)
            || atoms == 0 || atoms.ToString(CultureInfo.InvariantCulture) != fields[2])
            throw new ArgumentException("Invalid transfer amount or address.");
        return new(fields[0], fields[1], fields[2], fields[3]);
    }

    public static ulong? Units(string text)
    {
        var parts = text.Split('.');
        if (text.Length > 21 || parts.Length > 2 || parts.Any(p => p.Length == 0 || !p.All(char.IsAsciiDigit))
            || parts[0].Length > 1 && parts[0][0] == '0' || parts.Length == 2 && parts[1].Length > 8) return null;
        string fraction = parts.Length == 2 ? parts[1] : "";
        return ulong.TryParse(parts[0] + fraction.PadRight(8, '0'), NumberStyles.None, CultureInfo.InvariantCulture, out var n) ? n : null;
    }

    public sealed record Quote(string id, string txid, string from, string to, string amount, string fee, string total, string network);

    public Quote CheckQuote(string json)
    {
        var q = JsonSerializer.Deserialize<Quote>(json);
        if (q == null || q.network != "srn-localnet-1" || !BridgeHandshake.IsHex(q.id, 64) || !BridgeHandshake.IsHex(q.txid, 64) || q.from != From || q.to != To ||
            Units(q.amount) is not ulong a || a.ToString(CultureInfo.InvariantCulture) != Atoms ||
            Units(q.fee) is not ulong f || f == 0 || f > ulong.MaxValue - a || Units(q.total) != a + f)
            throw new IOException("Could not verify the transfer quote.");
        return q;
    }
}

public sealed record WalletSettings(string Directory, string Limit)
{
    public static WalletSettings Default => new(Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), "srn-friend", "keys"), "10");
    static string FileName => Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "SRN Browser", "wallet-settings.json");
    public static WalletSettings Load() => !File.Exists(FileName) ? Default :
        JsonSerializer.Deserialize<WalletSettings>(File.ReadAllText(FileName)) ?? throw new IOException("Invalid wallet settings.");
    public void Save()
    {
        if (!Path.IsPathFullyQualified(Directory) || Directory.StartsWith(@"\\") || WalletTransfer.Units(Limit) is not > 0)
            throw new ArgumentException("Choose a local wallet folder and a positive limit with up to eight decimal places.");
        System.IO.Directory.CreateDirectory(Path.GetDirectoryName(FileName)!);
        var tmp = FileName + "." + Guid.NewGuid() + ".tmp";
        File.WriteAllText(tmp, JsonSerializer.Serialize(this));
        File.Move(tmp, FileName, true);
    }
}
