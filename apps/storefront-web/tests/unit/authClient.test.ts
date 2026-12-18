import { ErrorResponse, UserManager } from "oidc-client-ts";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createOidcAuthClient } from "../../src/services/auth/authClient";

afterEach(() => vi.restoreAllMocks());

const restoreAfter = (error: Error) => {
  vi.spyOn(UserManager.prototype, "signinSilent").mockRejectedValue(error);
  return createOidcAuthClient("http://issuer.test", "storefront-web").restore();
};

describe("restoring a session", () => {
  it("finds nobody signed in", async () => {
    await expect(restoreAfter(new ErrorResponse({ error: "login_required" }))).resolves.toBeNull();
  });

  it.each([new Error("timeout"), new ErrorResponse({ error: "server_error" })])("fails when it cannot know (%s)", async (error) => {
    await expect(restoreAfter(error)).rejects.toBe(error);
  });
});
