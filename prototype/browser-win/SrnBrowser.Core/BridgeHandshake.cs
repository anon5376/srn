using System.Security.Cryptography;
using System.Text;

namespace SrnBrowser.Core;

internal sealed class BridgeHandshake(string token)
{
    readonly byte[] serverKey = Mac(Encoding.UTF8.GetBytes(token), "srn-bridge server v1");
    readonly byte[] clientKey = Mac(Encoding.UTF8.GetBytes(token), "srn-bridge client v1");

    static byte[] Mac(byte[] key, string text) => HMACSHA256.HashData(key, Encoding.ASCII.GetBytes(text));
    static string Hex(byte[] bytes) => Convert.ToHexString(bytes).ToLowerInvariant();
    internal static bool IsHex(string? text, int length) =>
        text?.Length == length && text.All(c => c is >= '0' and <= '9' or >= 'a' and <= 'f');

    internal string WalletConfirmation(string id) => Hex(Mac(Encoding.UTF8.GetBytes(token), "srn-wallet-confirm-v1 " + id));

    internal async Task<string> AuthenticateAsync(Stream stream, CancellationToken ct)
    {
        string client = Hex(RandomNumberGenerator.GetBytes(16));
        await stream.WriteAsync(Encoding.ASCII.GetBytes($"SRNAUTH1 {client}\r\n"), ct).ConfigureAwait(false);
        byte[] reply = new byte["SRNAUTH2 ".Length + 32 + 1 + 64 + 2];
        await stream.ReadExactlyAsync(reply, ct).ConfigureAwait(false);
        string line = Encoding.ASCII.GetString(reply);
        var fields = line[..^2].Split(' ');
        if (!line.EndsWith("\r\n", StringComparison.Ordinal) || fields is not ["SRNAUTH2", var server, var signature]
            || !IsHex(server, 32) || !IsHex(signature, 64) || !CryptographicOperations.FixedTimeEquals(
                Convert.FromHexString(signature), Mac(serverKey, "s" + client + server)))
            throw new IOException("The local SRN bridge failed authentication.");
        string transcript = server + client;
        string confirm = Hex(Mac(clientKey, "c" + transcript));
        await stream.WriteAsync(Encoding.ASCII.GetBytes($"SRNAUTH3 {confirm}\r\n"), ct).ConfigureAwait(false);
        return transcript;
    }

    internal bool Verify(string transcript, int status, string peer, string? name, string digest, string? proof)
    {
        string message = FormattableString.Invariant($"r{transcript}{status:D3}{peer}{name}{digest}");
        return IsHex(proof, 64) && CryptographicOperations.FixedTimeEquals(Convert.FromHexString(proof!), Mac(serverKey, message));
    }
}
