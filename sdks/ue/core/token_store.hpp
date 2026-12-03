// L2 Core: token store interface (isomorphic to cocos tokenStore.ts / unity ITokenStore).
// The platform persistence implementation (a UE-side platform secure store) is provided by the L3 adapter; MemoryTokenStore serves
// tests and no-persistence scenarios. Cold-start recovery = load returning a value means authenticated.
#ifndef COURIER_CORE_TOKEN_STORE_HPP
#define COURIER_CORE_TOKEN_STORE_HPP

#include <optional>

#include "types.hpp"

namespace courier {

struct TokenStore {
    virtual ~TokenStore() = default;
    virtual std::optional<SessionDto> load() = 0;
    virtual void save(const SessionDto& session) = 0;
    virtual void clear() = 0;
};

/// In-memory implementation (tests / no-persistence scenarios; lost on process exit).
class MemoryTokenStore : public TokenStore {
public:
    std::optional<SessionDto> load() override { return session_; }
    void save(const SessionDto& session) override { session_ = session; }
    void clear() override { session_.reset(); }

private:
    std::optional<SessionDto> session_;
};

}  // namespace courier

#endif  // COURIER_CORE_TOKEN_STORE_HPP
