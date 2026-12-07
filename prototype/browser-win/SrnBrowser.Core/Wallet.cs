using System.Text.Json;

namespace SrnBrowser.Core;

public static class Wallet
{
    public const string Home = "srn://wallet.self/";
    public static bool IsPage(string url) => url == "srn://wallet.self" || url.StartsWith(Home, StringComparison.Ordinal);

    public static string? Address(string value) => value.Length == 64 && value.All(char.IsAsciiHexDigit)
        ? value.ToLowerInvariant() : null;

    public static string? Query(string op, string value)
    {
        if (op == "tip" && value.Length == 0) return "/chain/tip";
        if (op != "lookup") return null;
        if (Address(value) is { } address) return "/chain/account/" + address;
        return SrnAddress.ValidName(value) ? "/chain/name/" + value : null;
    }

    public static bool CanReceive(string source, string current) => IsPage(source) && IsPage(current) && DocumentIdentity.WithoutFragment(source) == DocumentIdentity.WithoutFragment(current);

    public static bool CanOpen(string target, string? current, string? nativeTarget, bool nativeHistory, bool click, bool redirected) =>
        !IsPage(target) || !redirected && (target == nativeTarget || nativeHistory || (current != null &&
            (IsPage(current) || current == SrnAddress.StartUrl && click)));

    public static string[] Addresses(string directory, string op, string value)
    {
        string? address = Address(value);
        if (!(op == "list" && value == "" || op is "add" or "remove" && address != null))
            throw new ArgumentException("Enter a 64-character hex address.");
        Directory.CreateDirectory(directory);
        string path = Path.Combine(directory, "wallet-addresses.json");
        using var guard = new FileStream(path + ".lock", FileMode.OpenOrCreate, FileAccess.ReadWrite, FileShare.None);
        List<string> entries = [];
        if (File.Exists(path))
        {
            try
            {
                using var stream = File.OpenRead(path);
                if (stream.Length > 16384) throw new InvalidDataException();
                byte[] data = new byte[checked((int)stream.Length)];
                stream.ReadExactly(data);
                entries = JsonSerializer.Deserialize<List<string>>(data) ?? throw new InvalidDataException();
                if (entries.Count > 100 || entries.Any(a => a == null || Address(a) != a)) throw new InvalidDataException();
            }
            catch (Exception ex) when (ex is InvalidDataException or JsonException)
            {
                File.Move(path, path + "." + Guid.NewGuid() + ".bak");
                entries = [];
            }
        }
        if (op == "list" || op == "add" && entries.Contains(address!)) return entries.ToArray();
        if (op == "add")
        {
            if (entries.Count >= 100) throw new InvalidOperationException("You can save up to 100 addresses.");
            entries.Add(address!);
        }
        else entries.Remove(address!);
        File.WriteAllText(path + ".tmp", JsonSerializer.Serialize(entries));
        File.Move(path + ".tmp", path, true);
        return entries.ToArray();
    }
}

// A URL can occur several times in WebView2 history. Only the entry selected
// by native chrome may activate the wallet bridge after a history traversal.
public sealed class WalletHistoryGrant(int entryId, string target)
{
    ulong? navigation;
    readonly TaskCompletionSource<bool> verified = new(TaskCreationOptions.RunContinuationsAsynchronously);
    public Task<bool> Verified => verified.Task;

    public bool Start(string uri, ulong id, bool history, bool redirected)
    {
        if (verified.Task.IsCompleted || uri != target || !history || redirected) return false;
        navigation = id;
        return true;
    }

    public bool IsNavigation(ulong id) => navigation == id;
    public void Complete(ulong id, int currentEntry, string currentUrl)
    {
        if (IsNavigation(id) && currentEntry == entryId && currentUrl == target) verified.TrySetResult(true);
    }
    public void Cancel() => verified.TrySetResult(false);
}
