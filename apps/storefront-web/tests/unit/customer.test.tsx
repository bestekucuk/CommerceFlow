import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { AccountPage } from "../../src/features/account/AccountPage";
import { writeCart } from "../../src/features/cart/cartStorage";
import { CheckoutPage } from "../../src/features/checkout/CheckoutPage";
import { quote } from "./fixtures";
import { customer, fakeAuthClient, mockFetch, on, renderWithProviders } from "./support";

const ME = "/api/customer/v1/customers/me";
const ADDRESSES = `${ME}/addresses`;
const QUOTES = "/api/pricing/v1/quotes";
const HOME_ID = "11111111-1111-4111-8111-111111111111";
const WORK_ID = "22222222-2222-4222-8222-222222222222";

const home = { id: HOME_ID, name: "Ayşe Yılmaz", line1: "Bağdat Cad. 1", line2: null, city: "İstanbul", postalCode: "34710", country: "TR", isDefault: true };
const work = { id: WORK_ID, name: "Ayşe (iş)", line1: "Levent 5", line2: "Kat 3", city: "Ankara", postalCode: "06510", country: "TR", isDefault: false };

function profile(addresses: unknown[] = [home, work], extra: Record<string, unknown> = {}) {
  return { id: "c-1", email: "ayse@example.com", fullName: "Ayşe Yılmaz", phone: "+90 212 000 00 00", addresses, createdAt: "2026-12-01T10:00:00Z", ...extra };
}

function renderAccount() {
  return renderWithProviders(<AccountPage />, { route: "/account", path: "/account", authClient: fakeAuthClient(customer) });
}

describe("registration after sign-in", () => {
  it("calls POST /v1/customers/me once with the token, in the background", async () => {
    const { calls } = mockFetch(on("POST", ME, { status: 201, body: profile() }), on("GET", ME, { status: 200, body: profile() }));
    renderAccount();
    await screen.findByRole("heading", { name: "Saved addresses" });
    const posts = calls.filter((c) => c.method === "POST" && c.url === ME);
    expect(posts).toHaveLength(1);
    expect(posts[0]?.headers["authorization"]).toBe("Bearer token-1");
    expect(posts[0]?.body).toBeUndefined();
  });

  it("never breaks the page when customer-service is down", async () => {
    mockFetch(on("POST", ME, { status: 503, body: { title: "down", status: 503 } }), on("GET", ME, { status: 503, body: { title: "down", status: 503 } }));
    renderAccount();
    expect(await screen.findByRole("alert")).toHaveTextContent("could not be loaded");
    expect(screen.getByRole("heading", { name: /Hello, Ayşe/ })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Your orders" })).toHaveAttribute("href", "/orders");
  });

  it("is not called for guests", async () => {
    const { calls } = mockFetch();
    renderWithProviders(<AccountPage />, { route: "/account", path: "/account", authClient: fakeAuthClient(null) });
    await screen.findByRole("button", { name: "Sign in" });
    expect(calls).toHaveLength(0);
  });
});

describe("registration fallback and cache", () => {
  it("creates the record when the profile is not registered yet (GET 404, POST 201)", async () => {
    const notRegistered = { status: 404, body: { title: "not registered", status: 404 } };
    const { calls } = mockFetch(
      on("GET", ME, notRegistered),
      on("POST", ME, { status: 201, body: profile([]) }),
    );
    renderAccount();
    expect(await screen.findByRole("heading", { name: "Saved addresses" })).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "POST").length).toBeGreaterThanOrEqual(1);
  });

  it("shows the problem when the fallback registration answers 422 email-missing", async () => {
    mockFetch(
      on("GET", ME, { status: 404, body: { title: "not registered", status: 404 } }),
      on("POST", ME, { status: 422, body: { type: "https://commerceflow/problems/email-missing", title: "E-mail missing", status: 422 } }),
    );
    renderAccount();
    expect(await screen.findByRole("alert")).toHaveTextContent("E-mail missing");
    expect(screen.queryByRole("heading", { name: "Saved addresses" })).not.toBeInTheDocument();
  });

  it("reloads the profile after the background registration (changed e-mail shows)", async () => {
    let registered = false;
    mockFetch(
      on("POST", ME, () => {
        registered = true;
        return { status: 200, body: profile([home], { email: "new@example.com" }) };
      }),
      on("GET", ME, () => ({ status: 200, body: profile([home], { email: registered ? "new@example.com" : "old@example.com" }) })),
    );
    renderAccount();
    expect(await screen.findByText("new@example.com")).toBeInTheDocument();
  });

  it("tells the customer when a refresh after a change failed", async () => {
    let failing = false;
    mockFetch(
      on("POST", ME, { status: 200, body: profile() }),
      on("GET", ME, () => (failing ? { status: 500, body: { title: "Boom", status: 500 } } : { status: 200, body: profile() })),
      on("DELETE", `${ADDRESSES}/${WORK_ID}`, () => {
        failing = true;
        return { status: 204 };
      }),
    );
    renderAccount();
    await userEvent.click(await screen.findByRole("button", { name: "Delete address: Ayşe (iş), Levent 5, Ankara" }));
    await userEvent.click(screen.getByRole("button", { name: /Yes, delete/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("may be out of date");
  });
});

describe("another customer after sign-out or switch", () => {
  const other = { ...customer, sub: "u-2", email: "can@example.com", name: "Can Demir", accessToken: "token-2" };
  const profile2 = profile([{ ...work, id: "33333333-3333-4333-8333-333333333333", name: "Can Demir" }], { email: "can@example.com", fullName: "Can Demir" });

  it("does not show the previous customer's data after an account switch or sign-out", async () => {
    const auth = fakeAuthClient(customer);
    let current = profile();
    mockFetch(on("POST", ME, () => ({ status: 200, body: current })), on("GET", ME, () => ({ status: 200, body: current })));
    renderWithProviders(<AccountPage />, { route: "/account", path: "/account", authClient: auth });
    expect(await screen.findByLabelText("Address of Ayşe Yılmaz")).toBeInTheDocument();

    current = profile2;
    act(() => auth.emit(other));
    expect(await screen.findByLabelText("Address of Can Demir")).toBeInTheDocument();
    expect(screen.queryByLabelText("Address of Ayşe Yılmaz")).not.toBeInTheDocument();

    act(() => auth.emit(null));
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeInTheDocument();
    expect(screen.queryByLabelText("Address of Can Demir")).not.toBeInTheDocument();
  });
});

describe("account page: profile", () => {
  it("shows and saves full name and phone, clearing an empty phone", async () => {
    const { calls } = mockFetch(
      on("POST", ME, { status: 200, body: profile() }),
      on("GET", ME, { status: 200, body: profile() }),
      on("PUT", ME, (call) => ({ status: 200, body: profile([home, work], call.body as Record<string, unknown>) })),
    );
    renderAccount();
    const name = await screen.findByLabelText("Full name");
    expect(name).toHaveValue("Ayşe Yılmaz");
    expect(screen.getByLabelText("Phone")).toHaveValue("+90 212 000 00 00");
    await userEvent.clear(name);
    await userEvent.type(name, "Ayşe K.");
    await userEvent.clear(screen.getByLabelText("Phone"));
    await userEvent.click(screen.getByRole("button", { name: "Save details" }));
    expect(await screen.findByRole("status")).toHaveTextContent("Your details were saved.");
    expect(calls.find((c) => c.method === "PUT")?.body).toEqual({ fullName: "Ayşe K.", phone: null });
  });

  it.each([
    ["suggests the name given at registration", customer, customer.name],
    ["suggests nothing when the sign-in has no real name", { ...customer, givenName: null, name: "Customer" }, ""],
  ])("%s while none is saved", async (_title, user, expected) => {
    const unnamed = { status: 200, body: profile([], { fullName: null }) };
    mockFetch(on("POST", ME, unnamed), on("GET", ME, unnamed));
    renderWithProviders(<AccountPage />, { route: "/account", path: "/account", authClient: fakeAuthClient(user) });
    expect(await screen.findByLabelText("Full name")).toHaveValue(expected);
  });

  it("rejects an invalid phone number without calling the service", async () => {
    const { calls } = mockFetch(on("POST", ME, { status: 200, body: profile() }), on("GET", ME, { status: 200, body: profile() }));
    renderAccount();
    const phone = await screen.findByLabelText("Phone");
    await userEvent.clear(phone);
    await userEvent.type(phone, "abc");
    await userEvent.click(screen.getByRole("button", { name: "Save details" }));
    expect(await screen.findByText(/Use 5 to 20 digits/)).toBeInTheDocument();
    expect(phone).toHaveAttribute("aria-invalid", "true");
    expect(calls.filter((c) => c.method === "PUT")).toHaveLength(0);
  });
});

describe("account page: address book", () => {
  it("lists the addresses and marks the default", async () => {
    mockFetch(on("POST", ME, { status: 200, body: profile() }), on("GET", ME, { status: 200, body: profile() }));
    renderAccount();
    const home = await screen.findByLabelText("Address of Ayşe Yılmaz");
    expect(home).toHaveTextContent("Default");
    expect(screen.getByLabelText("Address of Ayşe (iş)")).not.toHaveTextContent("Default");
  });

  it("shows an empty state", async () => {
    mockFetch(on("POST", ME, { status: 200, body: profile([]) }), on("GET", ME, { status: 200, body: profile([]) }));
    renderAccount();
    expect(await screen.findByText(/no saved addresses yet/)).toBeInTheDocument();
  });

  it("shows the problem when loading fails and retries", async () => {
    let failing = true;
    mockFetch(
      on("POST", ME, { status: 200, body: profile() }),
      on("GET", ME, () => (failing ? { status: 500, body: { title: "Boom", status: 500 } } : { status: 200, body: profile() })),
    );
    renderAccount();
    expect(await screen.findByRole("alert")).toHaveTextContent("Boom");
    failing = false;
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("heading", { name: "Saved addresses" })).toBeInTheDocument();
  });

  it("adds an address with labelled fields", async () => {
    let added = false;
    const { calls } = mockFetch(
      on("POST", ME, { status: 200, body: profile([]) }),
      on("GET", ME, () => ({ status: 200, body: profile(added ? [home] : []) })),
      on("POST", ADDRESSES, () => {
        added = true;
        return { status: 201, body: home };
      }),
    );
    renderAccount();
    await userEvent.click(await screen.findByRole("button", { name: "Add address" }));
    expect(screen.getByLabelText("Recipient")).toHaveFocus();
    expect(screen.getByLabelText("Recipient")).toHaveValue("Ayşe Yılmaz"); // prefilled from the profile
    await userEvent.type(screen.getByLabelText("Address"), "Bağdat Cad. 1");
    await userEvent.type(screen.getByLabelText("Postal code"), "34710");
    await userEvent.type(screen.getByLabelText("City"), "İstanbul");
    await userEvent.click(screen.getByRole("button", { name: "Save address" }));
    await waitFor(() => expect(calls.some((c) => c.url === ADDRESSES)).toBe(true));
    expect(calls.find((c) => c.url === ADDRESSES)?.body).toEqual({
      name: "Ayşe Yılmaz", line1: "Bağdat Cad. 1", line2: null, city: "İstanbul", postalCode: "34710", country: "TR", isDefault: true,
    });
    expect(await screen.findByLabelText("Address of Ayşe Yılmaz")).toHaveTextContent("Default");
    await waitFor(() => expect(screen.getByRole("button", { name: "Add address" })).toHaveFocus());
  });

  it("explains missing fields and does not call the service", async () => {
    const { calls } = mockFetch(on("POST", ME, { status: 200, body: profile([]) }), on("GET", ME, { status: 200, body: profile([]) }));
    renderAccount();
    await userEvent.click(await screen.findByRole("button", { name: "Add address" }));
    await userEvent.click(screen.getByRole("button", { name: "Save address" }));
    expect(await screen.findByText("Enter the address")).toBeInTheDocument();
    expect(screen.getByLabelText("Address")).toHaveAttribute("aria-invalid", "true");
    expect(calls.filter((c) => c.url === ADDRESSES)).toHaveLength(0);
  });

  it("edits an address", async () => {
    const { calls } = mockFetch(
      on("POST", ME, { status: 200, body: profile() }),
      on("GET", ME, { status: 200, body: profile() }),
      on("PUT", `${ADDRESSES}/${WORK_ID}`, { status: 200, body: work }),
    );
    renderAccount();
    await userEvent.click(await screen.findByRole("button", { name: "Edit address: Ayşe (iş), Levent 5, Ankara" }));
    const city = screen.getByLabelText("City");
    await userEvent.clear(city);
    await userEvent.type(city, "İzmir");
    await userEvent.click(screen.getByRole("button", { name: "Save address" }));
    await waitFor(() => expect(calls.some((c) => c.method === "PUT" && c.url.endsWith(WORK_ID))).toBe(true));
    expect(calls.find((c) => c.method === "PUT" && c.url.endsWith(WORK_ID))?.body).toMatchObject({ city: "İzmir", line2: "Kat 3", isDefault: false });
    await waitFor(() => expect(screen.getByRole("button", { name: /^Edit address: Ayşe \(iş\)/ })).toHaveFocus());
  });

  it("returns focus to the Edit button when editing is cancelled", async () => {
    mockFetch(on("POST", ME, { status: 200, body: profile() }), on("GET", ME, { status: 200, body: profile() }));
    renderAccount();
    await userEvent.click(await screen.findByRole("button", { name: "Edit address: Ayşe (iş), Levent 5, Ankara" }));
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Edit address: Ayşe (iş), Levent 5, Ankara" })).toHaveFocus());
  });

  it("chooses another default address without sending the id", async () => {
    const { calls } = mockFetch(
      on("POST", ME, { status: 200, body: profile() }),
      on("GET", ME, { status: 200, body: profile() }),
      on("PUT", `${ADDRESSES}/${WORK_ID}`, { status: 200, body: { ...work, isDefault: true } }),
    );
    renderAccount();
    await userEvent.click(await screen.findByRole("button", { name: "Make default: Ayşe (iş), Levent 5, Ankara" }));
    await waitFor(() => expect(calls.some((c) => c.method === "PUT")).toBe(true));
    const body = calls.find((c) => c.method === "PUT")?.body as Record<string, unknown>;
    expect(body["isDefault"]).toBe(true);
    expect(body).not.toHaveProperty("id");
  });

  it("asks before deleting and keeps the address on cancel", async () => {
    let deleted = false;
    const { calls } = mockFetch(
      on("POST", ME, { status: 200, body: profile() }),
      on("GET", ME, () => ({ status: 200, body: profile(deleted ? [home] : [home, work]) })),
      on("DELETE", `${ADDRESSES}/${WORK_ID}`, () => {
        deleted = true;
        return { status: 204 };
      }),
    );
    renderAccount();
    await userEvent.click(await screen.findByRole("button", { name: "Delete address: Ayşe (iş), Levent 5, Ankara" }));
    const group = screen.getByRole("group", { name: /Confirm deleting the address: Ayşe \(iş\)/ });
    expect(within(group).getByRole("button", { name: "Keep" })).toHaveFocus();
    expect(calls.filter((c) => c.method === "DELETE")).toHaveLength(0);
    await userEvent.click(within(group).getByRole("button", { name: "Keep" }));
    expect(screen.queryByRole("group", { name: /Confirm deleting/ })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Delete address: Ayşe (iş), Levent 5, Ankara" })).toHaveFocus();
    expect(calls.filter((c) => c.method === "DELETE")).toHaveLength(0);

    await userEvent.click(screen.getByRole("button", { name: "Delete address: Ayşe (iş), Levent 5, Ankara" }));
    await userEvent.click(screen.getByRole("button", { name: /Yes, delete/ }));
    await waitFor(() => expect(calls.filter((c) => c.method === "DELETE")).toHaveLength(1));
    await waitFor(() => expect(screen.queryByLabelText("Address of Ayşe (iş)")).not.toBeInTheDocument());
  });
});

describe("checkout with saved addresses", () => {
  const priced = on("POST", QUOTES, { status: 201, body: quote([{ sku: "SHOE-42", quantity: 1, unit: 100 }]) });

  function renderCheckout(session = customer) {
    writeCart([{ sku: "SHOE-42", quantity: 1 }]);
    return renderWithProviders(<CheckoutPage />, { route: "/checkout", path: "/checkout", authClient: fakeAuthClient(session) });
  }

  it("prefills the default address and lets the customer pick another", async () => {
    mockFetch(priced, on("POST", ME, { status: 200, body: profile() }), on("GET", ME, { status: 200, body: profile() }));
    renderCheckout();
    await waitFor(() => expect(screen.getByLabelText("Address")).toHaveValue("Bağdat Cad. 1"));
    expect(screen.getByLabelText("City")).toHaveValue("İstanbul");
    expect(screen.getByLabelText("Saved address")).toHaveValue(HOME_ID);

    await userEvent.selectOptions(screen.getByLabelText("Saved address"), WORK_ID);
    expect(screen.getByLabelText("Address")).toHaveValue("Levent 5");
    expect(screen.getByLabelText("Address line 2 (optional)")).toHaveValue("Kat 3");
    expect(screen.getByLabelText("City")).toHaveValue("Ankara");
    expect(screen.getByLabelText("Full name")).toHaveValue("Ayşe (iş)");
  });

  it("never overwrites a country the customer already typed", async () => {
    let release: () => void = () => undefined;
    const gate = new Promise<void>((resolve) => (release = resolve));
    mockFetch(priced, on("POST", ME, { status: 200, body: profile() }), on("GET", ME, { status: 200, body: profile([{ ...home, country: "DE" }]) }));
    const realFetch = globalThis.fetch;
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input) === ME && (init?.method ?? "GET") === "GET") await gate;
      return realFetch(input, init);
    }) as typeof fetch;
    renderCheckout();
    const country = await screen.findByLabelText("Country code");
    await userEvent.clear(country);
    await userEvent.type(country, "FR");
    release();
    await screen.findByLabelText("Saved address");
    expect(country).toHaveValue("FR");
    expect(screen.getByLabelText("Address")).toHaveValue("");
  });

  it("clears untouched saved values on 'another address', keeps typed ones, and the select follows edits", async () => {
    mockFetch(priced, on("POST", ME, { status: 200, body: profile() }), on("GET", ME, { status: 200, body: profile() }));
    renderCheckout();
    await waitFor(() => expect(screen.getByLabelText("Address")).toHaveValue("Bağdat Cad. 1"));
    await userEvent.type(screen.getByLabelText("City"), "X");
    expect(screen.getByLabelText("Saved address")).toHaveValue("");
    await userEvent.selectOptions(screen.getByLabelText("Saved address"), "");
    expect(screen.getByLabelText("Address")).toHaveValue("");
    expect(screen.getByLabelText("City")).toHaveValue("İstanbulX");
  });

  it("drops the previous customer's address on sign-out but keeps typed input", async () => {
    const auth = fakeAuthClient(customer);
    writeCart([{ sku: "SHOE-42", quantity: 1 }]);
    mockFetch(priced, on("POST", ME, { status: 200, body: profile() }), on("GET", ME, { status: 200, body: profile() }));
    renderWithProviders(<CheckoutPage />, { route: "/checkout", path: "/checkout", authClient: auth });
    await waitFor(() => expect(screen.getByLabelText("Address")).toHaveValue("Bağdat Cad. 1"));
    await userEvent.type(screen.getByLabelText("Postal code"), "9");
    act(() => auth.emit(null));
    await waitFor(() => expect(screen.getByLabelText("Address")).toHaveValue(""));
    expect(screen.getByLabelText("Postal code")).toHaveValue("347109");
    expect(screen.getByLabelText("E-mail")).toHaveValue("");
    expect(screen.queryByLabelText("Saved address")).not.toBeInTheDocument();
  });

  it("never overwrites an address the customer already typed", async () => {
    let release: () => void = () => undefined;
    const gate = new Promise<void>((resolve) => (release = resolve));
    mockFetch(priced, on("POST", ME, { status: 200, body: profile() }), on("GET", ME, { status: 200, body: profile() }));
    // the profile arrives only after the customer has typed
    const realFetch = globalThis.fetch;
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      if (String(input) === ME && (init?.method ?? "GET") === "GET") await gate;
      return realFetch(input, init);
    }) as typeof fetch;
    renderCheckout();
    await userEvent.type(await screen.findByLabelText("Address"), "My own street 9");
    release();
    await screen.findByLabelText("Saved address");
    expect(screen.getByLabelText("Address")).toHaveValue("My own street 9");
    expect(screen.getByLabelText("City")).toHaveValue("");
  });

  it("works as before when customer-service is down", async () => {
    mockFetch(priced, on("POST", ME, { status: 503, body: { title: "down", status: 503 } }), on("GET", ME, { status: 503, body: { title: "down", status: 503 } }));
    renderCheckout();
    await screen.findByTestId("quote-total");
    expect(screen.queryByLabelText("Saved address")).not.toBeInTheDocument();
    expect(screen.getByLabelText("E-mail")).toHaveValue("ayse@example.com");
    expect(screen.getByRole("button", { name: "Place order" })).toBeEnabled();
  });

  it("guest checkout never calls the customer API", async () => {
    writeCart([{ sku: "SHOE-42", quantity: 1 }]);
    const { calls } = mockFetch(priced);
    renderWithProviders(<CheckoutPage />, { route: "/checkout", path: "/checkout", authClient: fakeAuthClient(null) });
    await screen.findByTestId("quote-total");
    expect(screen.queryByLabelText("Saved address")).not.toBeInTheDocument();
    expect(calls.filter((c) => c.url.includes("/customer/"))).toHaveLength(0);
  });
});
