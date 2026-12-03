// Contract test skeleton: assertions that the UE-side error enum / envelope DTOs match the fixtures (standalone compilation, no engine dependencies).
// Run:
//   cd sdks/ue/contract
//   g++ -std=c++17 -Wall -Wextra -o /tmp/courier_ue_contract_test contract_test.cpp && /tmp/courier_ue_contract_test
// Note: the hardcoded expected values in this file = the fixture snapshot; docs↔fixture↔generated consistency is checked by tools/contractgen,
//     and this file is the UE-side manual review gate — when adding a frozen code, update kExpectedCount and the spot-check values.
#include "errors.hpp"
#include "envelope.hpp"

#include <cstdio>
#include <cstring>
#include <string>

static int gFailed = 0;

#define CHECK(cond, msg)                                     \
    do {                                                     \
        if (!(cond)) {                                       \
            std::printf("FAIL: %s\n", msg);                  \
            gFailed++;                                       \
        }                                                    \
    } while (0)

int main() {
    using namespace courier;

    // Frozen code count (docs/contract/fixtures/errors.json v9 = 45).
    CHECK(static_cast<int>(ErrorCode::kCount) == 45, "kCount == 45");

    // Spot-check the frozen mappings (wire / HTTP / retryable).
    CHECK(std::strcmp(error_spec(ErrorCode::CommonInternal).wire, "COMMON_INTERNAL") == 0,
          "COMMON_INTERNAL wire");
    CHECK(error_spec(ErrorCode::CommonInternal).http == 500 &&
              error_spec(ErrorCode::CommonInternal).retryable,
          "COMMON_INTERNAL 500 retryable");
    CHECK(error_spec(ErrorCode::RateLimited).http == 429 &&
              error_spec(ErrorCode::RateLimited).retryable,
          "RATE_LIMITED 429 retryable");
    CHECK(error_spec(ErrorCode::CommonCapabilityDisabled).http == 501 &&
              !error_spec(ErrorCode::CommonCapabilityDisabled).retryable,
          "COMMON_CAPABILITY_DISABLED 501");
    CHECK(error_spec(ErrorCode::AuthEmailTaken).http == 409,
          "AUTH_EMAIL_TAKEN 409");
    CHECK(error_spec(ErrorCode::AuthAccountPendingDelete).http == 403 &&
              !error_spec(ErrorCode::AuthAccountPendingDelete).retryable,
          "AUTH_ACCOUNT_PENDING_DELETE 403");
    CHECK(error_spec(ErrorCode::AuthDeleteTokenInvalid).http == 401 &&
              !error_spec(ErrorCode::AuthDeleteTokenInvalid).retryable,
          "AUTH_DELETE_TOKEN_INVALID 401");
    CHECK(error_spec(ErrorCode::OauthProviderUnknown).http == 400 &&
              !error_spec(ErrorCode::OauthProviderUnknown).retryable,
          "OAUTH_PROVIDER_UNKNOWN 400");
    CHECK(error_spec(ErrorCode::OauthIdentityInvalid).http == 401 &&
              !error_spec(ErrorCode::OauthIdentityInvalid).retryable,
          "OAUTH_IDENTITY_INVALID 401");
    CHECK(error_spec(ErrorCode::OauthIdentityTaken).http == 409 &&
              !error_spec(ErrorCode::OauthIdentityTaken).retryable,
          "OAUTH_IDENTITY_TAKEN 409");
    CHECK(error_spec(ErrorCode::SupportAttachmentTooLarge).http == 413 &&
              !error_spec(ErrorCode::SupportAttachmentTooLarge).retryable,
          "SUPPORT_ATTACHMENT_TOO_LARGE 413");
    CHECK(error_spec(ErrorCode::SupportAttachmentLimit).http == 409 &&
              !error_spec(ErrorCode::SupportAttachmentLimit).retryable,
          "SUPPORT_ATTACHMENT_LIMIT 409");
    CHECK(error_spec(ErrorCode::SupportPenaltyNotFound).http == 404 &&
              !error_spec(ErrorCode::SupportPenaltyNotFound).retryable,
          "SUPPORT_PENALTY_NOT_FOUND 404");
    CHECK(error_spec(ErrorCode::SupportAppealExists).http == 409 &&
              !error_spec(ErrorCode::SupportAppealExists).retryable,
          "SUPPORT_APPEAL_EXISTS 409");
    CHECK(error_spec(ErrorCode::MailNotFound).http == 404 &&
              !error_spec(ErrorCode::MailNotFound).retryable,
          "MAIL_NOT_FOUND 404");
    CHECK(error_spec(ErrorCode::CdkNotFound).http == 404 &&
              !error_spec(ErrorCode::CdkNotFound).retryable,
          "CDK_NOT_FOUND 404");
    CHECK(error_spec(ErrorCode::CdkExhausted).http == 409 &&
              !error_spec(ErrorCode::CdkExhausted).retryable,
          "CDK_EXHAUSTED 409");
    CHECK(error_spec(ErrorCode::AppVersionUnsupported).http == 426,
          "APP_VERSION_UNSUPPORTED 426");
    CHECK(error_spec(ErrorCode::RealnameCurfewBlocked).http == 403 &&
              !error_spec(ErrorCode::RealnameCurfewBlocked).retryable,
          "REALNAME_CURFEW_BLOCKED 403");
    CHECK(error_spec(ErrorCode::RealnameChargeBlocked).http == 403 &&
              !error_spec(ErrorCode::RealnameChargeBlocked).retryable,
          "REALNAME_CHARGE_BLOCKED 403");
    CHECK(error_spec(ErrorCode::CommonUnavailable).http == 503 &&
              error_spec(ErrorCode::CommonUnavailable).retryable,
          "COMMON_UNAVAILABLE 503 retryable");

    // Parse round-trip over all codes.
    for (int i = 0; i < static_cast<int>(ErrorCode::kCount); i++) {
        const ErrorCode code = static_cast<ErrorCode>(i);
        ErrorCode out;
        if (!parse_error_code(error_spec(code).wire, out) || out != code) {
            std::printf("FAIL: parse 往返 %s\n", error_spec(code).wire);
            gFailed++;
        }
    }
    ErrorCode junk;
    CHECK(!parse_error_code("NOT_A_CODE", junk), "未知 wire code 返回 false");

    // Domain prefix registry.
    std::size_t prefixCount = 0;
    const char* const* prefixes = error_prefixes(prefixCount);
    CHECK(prefixCount == 16, "域前缀 16 个");
    bool hasRate = false;
    for (std::size_t i = 0; i < prefixCount; i++) {
        if (std::strcmp(prefixes[i], "RATE") == 0) hasRate = true;
    }
    CHECK(hasRate, "域前缀含 RATE");

    // Envelope wire key constants (primitives.md Frozen v1).
    CHECK(std::strcmp(ApiError::kKeyCode, "code") == 0, "key: code");
    CHECK(std::strcmp(ApiError::kKeyMessage, "message") == 0, "key: message");
    CHECK(std::strcmp(ApiError::kKeyRetryable, "retryable") == 0, "key: retryable");
    CHECK(std::strcmp(ErrorEnvelope::kKeyError, "error") == 0, "key: error");
    CHECK(std::strcmp(ErrorEnvelope::kKeyTraceId, "traceId") == 0, "key: traceId");
    CHECK(std::strcmp(SuccessEnvelope<int>::kKeyData, "data") == 0, "key: data");
    CHECK(std::strcmp(Page<int>::kKeyItems, "items") == 0, "key: items");
    CHECK(std::strcmp(Page<int>::kKeyNextCursor, "nextCursor") == 0, "key: nextCursor");

    // DTO structure round-trip (manual assignment).
    ErrorEnvelope env;
    env.error.code = "AUTH_TOKEN_EXPIRED";
    env.error.message = "session expired";
    env.error.retryable = false;
    env.traceId = std::string(32, 'a');
    CHECK(env.error.code == "AUTH_TOKEN_EXPIRED" && !env.error.retryable &&
              env.traceId.size() == 32,
          "失败信封往返");

    Page<int> page;
    page.items = {1, 2};
    page.nextCursor = "";  // empty string = last page
    CHECK(page.items.size() == 2 && page.nextCursor.empty(), "分页往返");

    if (gFailed > 0) {
        std::printf("ue contract tests: %d failed\n", gFailed);
        return 1;
    }
    std::printf("ue contract tests: all green\n");
    return 0;
}
