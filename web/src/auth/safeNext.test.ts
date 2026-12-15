import { describe, it, expect, vi } from "vitest";
import { authPageHref, goNext, leavesRootRouter, rootAuthHref, safeNext } from "./safeNext";
import { rememberCanonicalSlug } from "../tenant/context";
import { stubLocation } from "../test/stubLocation";

describe("safeNext", () => {
  it("keeps a same-app path and refuses others", () => {
    expect(safeNext("/permits/PV-1")).toBe("/permits/PV-1");
    expect(safeNext("//evil.com")).toBe("/");
    expect(safeNext("/\\evil.example.com")).toBe("/");
    expect(safeNext("/\\t/evil.example.com")).toBe("/");
    expect(safeNext("/\t/evil.example.com")).toBe("/");
    expect(safeNext("/permits\\evil")).toBe("/");
    expect(safeNext("https://evil.com")).toBe("/");
    expect(safeNext(null)).toBe("/");
  });
});

describe("leavesRootRouter", () => {
  it("is true only for a path that names a town", () => {
    expect(leavesRootRouter("/provincetown/console")).toBe(true);
    expect(leavesRootRouter("/provincetown/admin")).toBe(true);
    expect(leavesRootRouter("/console/authorities")).toBe(false);
    expect(leavesRootRouter("/console/municipalities")).toBe(false);
    expect(leavesRootRouter("/admin/municipalities")).toBe(false);
    expect(leavesRootRouter("/")).toBe(false);
  });
});

describe("rootAuthHref", () => {
  it("sends a town page to the root with the town in next", () => {
    expect(rootAuthHref("login", "", "/provincetown")).toBe("/login?next=%2Fprovincetown%2F");
    expect(rootAuthHref("login", "?next=%2Finvoices%2Finv-9", "/provincetown")).toBe("/login?next=%2Fprovincetown%2Finvoices%2Finv-9");
    expect(rootAuthHref("login", "?next=%2Fgloucester%2Fapply", "/provincetown")).toBe("/login?next=%2Fgloucester%2Fapply");
    expect(rootAuthHref("login", "?next=%2F%2Fevil.com", "/provincetown")).toBe("/login?next=%2Fprovincetown%2F");
    expect(rootAuthHref("login", "?next=%2F%5Cevil.example.com", "/provincetown")).toBe("/login?next=%2Fprovincetown%2F");
    expect(rootAuthHref("login", "?next=https%3A%2F%2Fevil.com", "/provincetown")).toBe("/login?next=%2Fprovincetown%2F");
    expect(rootAuthHref("set-password", "?token=abc", "/provincetown")).toBe("/set-password?token=abc&next=%2Fprovincetown%2F");
  });
});

describe("authPageHref", () => {
  it("is the root sign-in page with the page of the town in next", () => {
    expect(authPageHref("login", "/provincetown/permits/PV-1?tab=docs")).toBe("/login?next=%2Fprovincetown%2Fpermits%2FPV-1%3Ftab%3Ddocs");
    expect(authPageHref("register", "/provincetown/")).toBe("/register?next=%2Fprovincetown%2F");
  });
});

// This file runs in the town project: the context is "provincetown". There is no ContextShell,
// so a move to another context falls back to a document load (stubLocation captures it).
describe("goNext", () => {
  it("moves inside this town with the router, without the base path of the town", () => {
    const { assign } = stubLocation();
    const nav = vi.fn();
    goNext(nav, "/provincetown/invoices/inv-9?x=1");
    goNext(nav, "/provincetown", { replace: true });
    expect(nav).toHaveBeenNthCalledWith(1, "/invoices/inv-9?x=1", undefined);
    expect(nav).toHaveBeenNthCalledWith(2, "/", { replace: true });
    expect(assign).not.toHaveBeenCalled();
  });

  it("moves to another context with switchContext", () => {
    const { assign, replace } = stubLocation();
    const nav = vi.fn();
    goNext(nav, "/gloucester/apply?x=1");
    goNext(nav, "/towns", { replace: true });
    expect(assign).toHaveBeenCalledWith("/gloucester/apply?x=1");
    expect(replace).toHaveBeenCalledWith("/towns");
    expect(nav).not.toHaveBeenCalled();
  });

  it("rewrites remembered alias slugs to the canonical slug", () => {
    const { assign } = stubLocation();
    const nav = vi.fn();
    rememberCanonicalSlug("ptown", "provincetown");
    goNext(nav, "/ptown/invoices/inv-9?x=1");
    expect(nav).toHaveBeenCalledWith("/invoices/inv-9?x=1", undefined);
    expect(assign).not.toHaveBeenCalled();

    rememberCanonicalSlug("glou", "gloucester-ma");
    goNext(nav, "/glou/apply?x=2");
    expect(assign).toHaveBeenCalledWith("/gloucester-ma/apply?x=2");
  });
});
