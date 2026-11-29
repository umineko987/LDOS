import { MutationObserver, onlineManager } from "@tanstack/svelte-query";
import { describe, expect, it, vi } from "vitest";

import { ApiError } from "./errors.ts";
import { createQueryClient, shouldRetry } from "./query-client.ts";

describe("query client", () => {
  it("4xx 不重试，其余失败最多重试两次", () => {
    expect(shouldRetry(0, new ApiError({ status: 404, code: "not_found" }))).toBe(false);
    expect(shouldRetry(0, new ApiError({ status: 503, code: "http_error" }))).toBe(true);
    expect(shouldRetry(1, new ApiError({ code: "network_error" }))).toBe(true);
    expect(shouldRetry(2, new Error("x"))).toBe(false);
  });

  it("平台报告离线时，本机 GET 仍立即执行", async () => {
    const online = onlineManager.isOnline();
    onlineManager.setOnline(false);
    try {
      const queryFn = vi.fn(async () => "local");
      const response = createQueryClient().fetchQuery({ queryKey: ["local"], queryFn });
      expect(queryFn).toHaveBeenCalledOnce();
      await expect(response).resolves.toBe("local");
    } finally {
      onlineManager.setOnline(online);
    }
  });

  it("默认选项：不在聚焦时刷新，写操作不重试", async () => {
    const client = createQueryClient();
    const defaults = client.getDefaultOptions();
    expect(defaults.queries).toMatchObject({ retry: shouldRetry, staleTime: 5_000, refetchOnWindowFocus: false });
    const mutationFn = vi.fn(async () => { throw new ApiError({ status: 503, code: "http_error" }); });
    await expect(new MutationObserver(client, { mutationFn }).mutate()).rejects.toMatchObject({ status: 503 });
    expect(mutationFn).toHaveBeenCalledOnce();
  });
});
