// Courier Unity SDK minimal runnable example: wire up -> login -> receive announcements -> file a ticket.
//
// The SDK's pure logic layer (Core/Service) has zero engine dependencies, so this example exercises the whole chain straight under dotnet
// (same footing as CI); when going into the engine only two things change: transport and storage (see "swapping into the engine" at the end of the file).
//
// Running:
//   1) Start the local gateway: cd gateway && go build -o /tmp/courier-gateway ./cmd/gateway
//      && /tmp/courier-gateway (default :8080, overridable via COURIER_GATEWAY_ADDR)
//   2) dotnet run --project examples/unity -- <endpoint>
//      e.g. dotnet run --project examples/unity -- http://127.0.0.1:18099
//
// There are only two integration points: CourierConfig (gameId/env = scope headers) + ITransport/ITokenStore adapters.
using System;
using System.Collections.Generic;
using System.Net.Http;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;
using Courier.Identity;
using Courier.Service;

// CourierClient lives in the root Courier namespace; everything else (Core transport/storage, Identity DTOs,
// Service domain pieces) sits in its own sub-namespace.
using Courier;

// The integrator implements ITransport: inside an engine swap in UnityWebRequest, same shape (network exceptions normalize to TransportException).
public sealed class HttpClientTransport : ITransport
{
    private readonly HttpClient _http = new HttpClient();

    public async Task<TransportResponse> SendAsync(TransportRequest request, CancellationToken ct)
    {
        try
        {
            using var msg = new HttpRequestMessage(new HttpMethod(request.Method), request.Url);
            foreach (var kv in request.Headers)
            {
                msg.Headers.TryAddWithoutValidation(kv.Key, kv.Value);
            }
            if (request.JsonBody != null)
            {
                msg.Content = new StringContent(request.JsonBody, Encoding.UTF8, "application/json");
            }
            using var resp = await _http.SendAsync(msg, ct).ConfigureAwait(false);
            var body = await resp.Content.ReadAsStringAsync(ct).ConfigureAwait(false);
            return new TransportResponse { StatusCode = (int)resp.StatusCode, Headers = new Dictionary<string, string>(), Body = body };
        }
        catch (Exception e)
        {
            throw new TransportException("http transport failed: " + e.Message, e);
        }
    }
}

// In-memory store for demo purposes; for a real integration switch to platform secure storage (architecture red line: plaintext PlayerPrefs forbidden).
public sealed class MemoryTokenStore : ITokenStore
{
    private StoredTokens _tokens;

    public StoredTokens Load() { return _tokens; }
    public void Save(StoredTokens tokens) { _tokens = tokens; }
    public void Clear() { _tokens = null; }
}

public static class Program
{
    public static async Task Main(string[] args)
    {
        var endpoint = args.Length > 0 ? args[0] : "http://127.0.0.1:8080";

        // 1) Wire up: config is the scope (gameId/env); transport and storage are integrator adapter pieces.
        var client = new CourierClient(
            new CourierConfig("game_demo", "prod", endpoint),
            new HttpClientTransport(),
            new MemoryTokenStore());
        var services = new CourierServices(client);

        // Init: an empty store sends no request, it only sets the lifecycle machine to Ready (needed by later login orchestration).
        await client.InitAsync(CancellationToken.None);

        // 2) Login: silent guest login (does not block entering the game).
        var session = await client.GuestAsync(
            new GuestRequest { DeviceId = "example-device-1" }, CancellationToken.None);
        Console.WriteLine("login: type=" + session.Account.Type + " id=" + session.Account.Id);

        // 3) Receive announcements: visible anonymously; an empty list is normal when the local gateway has no published data.
        var page = await services.Announcements.ListAsync(20, null, CancellationToken.None);
        Console.WriteLine("announcements: " + page.Items.Count);
        foreach (var item in page.Items)
        {
            Console.WriteLine("  [" + item.Severity + "] " + item.Title);
        }

        // 4) File a ticket: after submitting, the detail is fetched and the message carries the player's first post.
        var ticket = await services.Support.CreateTicketAsync(new CreateTicketRequest
        {
            Title = "示例:闪退反馈",
            Body = "启动即崩溃,登录账号 " + session.Account.Id,
        }, CancellationToken.None);
        Console.WriteLine("ticket: id=" + ticket.Id + " status=" + ticket.Status);
        var detail = await services.Support.GetTicketAsync(ticket.Id, CancellationToken.None);
        Console.WriteLine("detail: messages=" + detail.Messages.Count);
        Console.WriteLine("example: done");
    }
}
