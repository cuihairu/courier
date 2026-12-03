// L3 platform adaptation (UE engine-independent persistence): a file-backed TokenStore.
// The session is written to disk through a file read/write surface provided by the integrator (on the engine side it maps to the platform
// secure storage directory, e.g. Saved/ or the user-preferences directory); corrupt/unreadable data is treated as "unauthenticated" and wiped, never thrown.
// Pure ISO C++17 with no engine dependencies; file I/O goes through the injected FileSystem seam (implemented separately by the engine and tests).
#ifndef COURIER_CORE_FILE_TOKEN_STORE_HPP
#define COURIER_CORE_FILE_TOKEN_STORE_HPP

#include <functional>
#include <optional>
#include <string>

#include "json.hpp"
#include "token_store.hpp"
#include "types.hpp"

namespace courier {

/// File-system seam (minimal surface; the engine side maps it per platform, tests use real files or an in-memory fake).
/// read_file returns true on success with out filled in, false on failure (missing/unreadable → unauthenticated).
/// write_file overwrites; remove_file deletes (a missing file counts as success).
struct FileSystem {
    virtual ~FileSystem() = default;
    virtual bool read_file(const std::string& path, std::string& out) = 0;
    virtual bool write_file(const std::string& path, const std::string& contents) = 0;
    virtual bool remove_file(const std::string& path) = 0;
};

/// Session shape validation (contract auth.md session data model): a valid session must be an object and all five
/// mandatory credential/device fields must be non-empty strings — missing/empty-string/non-string means not a session.
/// (load uses it to distinguish "valid JSON but not a session object" from a real session; corrupt data is wiped as unauthenticated.)
inline bool is_session_dto(const json::Value& v) {
    if (!v.is_object()) {
        return false;
    }
    const char* required[] = {"accessToken", "refreshToken", "accessExpiresAt",
                              "refreshExpiresAt", "deviceId"};
    for (const char* key : required) {
        const json::Value* f = v.find(key);
        if (f == nullptr || !f->is_string() || f->as_string().empty()) {
            return false;
        }
    }
    return true;
}

/// File-persisted TokenStore (through the injected FileSystem; the whole session is JSON-serialized; clear deletes the file).
class FileTokenStore : public TokenStore {
public:
    FileTokenStore(FileSystem* fs, std::string path,
                   std::function<void(const std::string&)> on_error = nullptr)
        : fs_(fs), path_(std::move(path)), on_error_(std::move(on_error)) {}

    std::optional<SessionDto> load() override {
        std::string raw;
        if (fs_ == nullptr || !fs_->read_file(path_, raw) || raw.empty()) {
            return std::nullopt;  // missing/unreadable: treated as unauthenticated
        }
        json::Value v;
        std::string err;
        if (!json::parse(raw, v, err)) {
            if (!fs_->remove_file(path_)) {
                report_error("load: corrupt data clear failed for " + path_);
            }
            return std::nullopt;
        }
        if (!is_session_dto(v)) {
            // valid JSON but not a session object (string/number/array/`{}`/missing fields/empty token): wiped as unauthenticated.
            if (!fs_->remove_file(path_)) {
                report_error("load: non-session clear failed for " + path_);
            }
            return std::nullopt;
        }
        return decode_session(v);
    }

    void save(const SessionDto& session) override {
        if (fs_ == nullptr) {
            return;
        }
        if (!fs_->write_file(path_, encode_session(session).dump())) {
            report_error("save: write_file failed for " + path_);
        }
    }

    void clear() override {
        if (fs_ == nullptr) {
            return;
        }
        if (!fs_->remove_file(path_)) {
            report_error("clear: remove_file failed for " + path_);
        }
    }

private:
    void report_error(const std::string& message) const {
        if (on_error_) {
            on_error_(message);
        }
    }

    FileSystem* fs_;
    std::string path_;
    std::function<void(const std::string&)> on_error_;
};

}  // namespace courier

#endif  // COURIER_CORE_FILE_TOKEN_STORE_HPP
