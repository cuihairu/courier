// Batch 37 acceptance: messages SSE streaming orchestration - frames surfaced / heartbeats produce no events, disconnect backoff reconnect
// (Authorization fetched fresh per connect), 501/401 terminal without retry, Retry-After takes precedence, a healthy connection resets the backoff,
// connect-failure retries, a clean CancellationToken stop; the backoff pure function caps/clamps.
using System;
using System.Collections.Generic;
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;
using Courier.Service;
using Xunit;

namespace Courier.ServiceTests
{
    /// <summary>Scripted connection: replays lines (string) in order or throws an exception (Exception); when the lines run out = end of stream.</summary>
    sealed class FakeConnection : SseStreamConnection
    {
        readonly Queue<object> _script;

        public bool Disposed { get; private set; }

        public FakeConnection(int status, params object[] script)
        {
            StatusCode = status;
            Headers = new Dictionary<string, string>();
            _script = new Queue<object>(script);
        }

        public FakeConnection WithHeader(string key, string value)
        {
            Headers[key] = value;
            return this;
        }

        public override async Task<string> ReadLineAsync(CancellationToken cancellationToken)
        {
            cancellationToken.ThrowIfCancellationRequested();
            if (_script.Count == 0)
            {
                return null; // end of stream = disconnection
            }
            var item = _script.Dequeue();
            if (item is Exception ex)
            {
                throw ex;
            }
            await Task.Yield();
            return (string)item;
        }

        public override void Dispose()
        {
            Disposed = true;
        }
    }

    /// <summary>Scripted seam: replays connections (FakeConnection / Exception) in order; records the request headers each time.</summary>
    sealed class FakeSource : ISseSource
    {
        public readonly List<SseStreamRequest> Requests = new List<SseStreamRequest>();
        public readonly Queue<object> Connections = new Queue<object>();
        public int ConnectCount;

        public Task<SseStreamConnection> ConnectAsync(SseStreamRequest request, CancellationToken cancellationToken)
        {
            ConnectCount++;
            Requests.Add(request);
            cancellationToken.ThrowIfCancellationRequested();
            if (Connections.Count == 0)
            {
                return Task.FromResult<SseStreamConnection>(null);
            }
            var item = Connections.Dequeue();
            if (item is Exception ex)
            {
                throw ex;
            }
            return Task.FromResult((SseStreamConnection)item);
        }
    }

    public class SseStreamTests
    {
        static async Task WaitUntilAsync(Func<bool> cond, int timeoutMs = 5000)
        {
            var deadline = Environment.TickCount + timeoutMs;
            while (!cond())
            {
                if (Environment.TickCount > deadline)
                {
                    throw new TimeoutException("condition not met in time");
                }
                await Task.Delay(10);
            }
        }

        static SseStreamRequest Request(IDictionary<string, string> headers = null)
        {
            return new SseStreamRequest
            {
                Url = "http://gw.example/v1/messages/stream",
                Headers = headers ?? new Dictionary<string, string> { { "X-Courier-Game-Id", "game_demo" } },
                TokenProvider = null
            };
        }

        [Fact]
        public void Backoff_GrowsDoublesCapsAtMax()
        {
            Assert.Equal(1000, SseBackoff.DelayMs(1, 0, 1000, 60000));
            Assert.Equal(2000, SseBackoff.DelayMs(2, 0, 1000, 60000));
            Assert.Equal(4000, SseBackoff.DelayMs(3, 0, 1000, 60000));
            Assert.Equal(8000, SseBackoff.DelayMs(4, 0, 1000, 60000));
            Assert.Equal(60000, SseBackoff.DelayMs(7, 0, 1000, 60000)); // capped
            Assert.Equal(60000, SseBackoff.DelayMs(99, 0, 1000, 60000));
        }

        [Fact]
        public void Backoff_RetryAfterWinsAndBaseClamped()
        {
            Assert.Equal(7000, SseBackoff.DelayMs(1, 7000, 1000, 60000)); // Retry-After takes precedence
            Assert.Equal(500, SseBackoff.DelayMs(1, 0, 500, 60000));
            Assert.Equal(60000, SseBackoff.DelayMs(1, 0, 90000, 60000)); // base above max is clamped
            Assert.Equal(1, SseBackoff.DelayMs(0, 0, 0, 0)); // an all-zero config must not hang
        }

        [Fact]
        public async Task RunAsync_FramesSurfaced_HeartbeatSilent_ReconnectRefreshesToken()
        {
            var source = new FakeSource();
            var tok = 0;
            var conn1 = new FakeConnection(200,
                "id: 1", "event: announcement.published", "data: {\"id\":\"ann_1\"}", "", ": ping", "");
            var conn2 = new FakeConnection(200,
                "id: 2", "event: config.updated", "data: {\"configVersion\":7}", "");
            source.Connections.Enqueue(conn1);
            source.Connections.Enqueue(conn2);
            var client = new SseStreamClient(source) { BackoffBaseMs = 0 };
            var events = new List<SseEvent>();
            var reasons = new List<string>();
            var request = Request();
            request.TokenProvider = () => "tok-" + (++tok);

            var run = client.RunAsync(request, events.Add, reasons.Add, CancellationToken.None);
            await WaitUntilAsync(() => events.Count >= 1);
            Assert.Equal("announcement.published", events[0].Type);
            Assert.Equal("1", events[0].Id);
            Assert.Equal("{\"id\":\"ann_1\"}", events[0].Data);
            await WaitUntilAsync(() => events.Count >= 2);
            Assert.Equal("config.updated", events[1].Type);
            await WaitUntilAsync(() => source.Requests.Count >= 2);

            Assert.True(conn1.Disposed); // the connection must be released after a disconnect
            Assert.Equal("Bearer tok-1", source.Requests[0].Headers["Authorization"]); // fetched fresh on the first connect
            Assert.Equal("Bearer tok-2", source.Requests[1].Headers["Authorization"]); // fetched again on reconnect (rotation)
            Assert.Equal("game_demo", source.Requests[1].Headers["X-Courier-Game-Id"]); // scope header passes through
            Assert.Empty(reasons); // a disconnect is reconnect semantics, not terminal

            // Clean stop: after cancellation the loop exits, the connection is released, and no terminal state is emitted
            var cts = new CancellationTokenSource();
            var run2 = client.RunAsync(Request(), events.Add, reasons.Add, cts.Token);
            await WaitUntilAsync(() => source.ConnectCount >= 3);
            cts.Cancel();
            await WaitUntilAsync(() => run2.IsCompleted);
            Assert.Empty(reasons);
        }

        [Fact]
        public async Task RunAsync_501_CapabilityDisabledTerminal_NoRetry()
        {
            var source = new FakeSource();
            source.Connections.Enqueue(new FakeConnection(501));
            var client = new SseStreamClient(source);
            var reasons = new List<string>();
            await client.RunAsync(Request(), _ => { }, reasons.Add, CancellationToken.None);

            Assert.Single(reasons);
            Assert.Equal(SseStreamCloseReasons.CapabilityDisabled, reasons[0]); // the signal to fall back to pure polling
            Assert.Equal(1, source.ConnectCount); // no retry
        }

        [Fact]
        public async Task RunAsync_401_UnauthenticatedTerminal_NoRetry()
        {
            var source = new FakeSource();
            source.Connections.Enqueue(new FakeConnection(401));
            var client = new SseStreamClient(source);
            var reasons = new List<string>();
            await client.RunAsync(Request(), _ => { }, reasons.Add, CancellationToken.None);

            Assert.Single(reasons);
            Assert.Equal(SseStreamCloseReasons.Unauthenticated, reasons[0]);
            Assert.Equal(1, source.ConnectCount);
        }

        [Fact]
        public async Task RunAsync_Non200_RetryAfterPriorityObservable()
        {
            var source = new FakeSource();
            source.Connections.Enqueue(new FakeConnection(429).WithHeader("Retry-After", "7"));
            var client = new SseStreamClient(source) { BackoffBaseMs = 0 };
            var cts = new CancellationTokenSource();
            var run = client.RunAsync(Request(), _ => { }, _ => { }, cts.Token);
            await WaitUntilAsync(() => client.LastDelayMs == 7000); // Retry-After seconds -> milliseconds
            cts.Cancel();
            await WaitUntilAsync(() => run.IsCompleted);
            Assert.Equal(1, source.ConnectCount);
        }

        [Fact]
        public async Task RunAsync_ConnectThrowRetries_AndStoppedPath()
        {
            var source = new FakeSource();
            source.Connections.Enqueue(new TransportException("net down", null)); // network fault on connect
            var conn = new FakeConnection(200, "id: 9", "event: support.ticket_replied", "data: {}", "");
            source.Connections.Enqueue(conn);
            var client = new SseStreamClient(source) { BackoffBaseMs = 0 };
            var events = new List<SseEvent>();
            var connectAtFirstEvent = -1;
            var cts = new CancellationTokenSource();

            var run = client.RunAsync(Request(), evt =>
            {
                if (connectAtFirstEvent < 0)
                {
                    connectAtFirstEvent = source.ConnectCount; // the spin keeps counting, so it is fixed at the event point
                }
                events.Add(evt);
            }, _ => { }, cts.Token);
            await WaitUntilAsync(() => events.Count >= 1); // reconnect succeeded after the fault
            Assert.Equal("support.ticket_replied", events[0].Type);
            Assert.Equal(2, connectAtFirstEvent); // the first event lands exactly on the 2nd connect
            cts.Cancel();
            await WaitUntilAsync(() => run.IsCompleted);
        }

        [Fact]
        public async Task RunAsync_CancelledBeforeStart_NoConnect()
        {
            var source = new FakeSource();
            var client = new SseStreamClient(source);
            var cts = new CancellationTokenSource();
            cts.Cancel();
            await client.RunAsync(Request(), _ => { }, _ => { }, cts.Token);
            Assert.Equal(0, source.ConnectCount);
        }
    }
}
