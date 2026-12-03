// L2 Core: clock injection (pure-logic unit tests use FixedClock; Adapter overrides when the platform needs no real time source).
using System;

namespace Courier.Core
{
    public interface IClock
    {
        DateTimeOffset UtcNow { get; }
    }

    /// <summary>Default system clock (UTC).</summary>
    public sealed class SystemClock : IClock
    {
        public static readonly SystemClock Instance = new SystemClock();
        public DateTimeOffset UtcNow { get { return DateTimeOffset.UtcNow; } }
    }
}
