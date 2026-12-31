import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { keys } from "@/api/keys";
import type {
  AdminSettings,
  AuthProvider,
  AutoUpdateStatus,
  BackupCheck,
  BackupPlace,
  System,
} from "@/api/types";
import { setLocale } from "@/i18n";
import { instance, makeAccount, makeProject, makeWorkspace } from "@/test/fixtures";
import { mockApi, problem } from "@/test/mock-api";
import { renderApp } from "@/test/render";

function makeSettings(overrides: Partial<AdminSettings> = {}): AdminSettings {
  return {
    name: "Kura",
    registration: "closed",
    google: false,
    google_domains: [],
    github: false,
    workspace_creation: "everyone",
    require_email_verification: false,
    oidc: false,
    oidc_join: false,
    version_check: true,
    job_steps_days: 30,
    auto_update_mode: "off",
    auto_update_wait_hours: 24,
    auto_update_quiet_start: "",
    auto_update_quiet_end: "",
    auto_update_quiet_tz: "UTC",
    auto_update_paused: false,
    reports_project_id: "",
    reports_enabled: false,
    reports_reason: "",
    ...overrides,
  };
}

function makeProviders(
  overrides: Partial<Record<"google" | "github" | "oidc", Partial<AuthProvider>>> = {},
): AuthProvider[] {
  return (["google", "github", "oidc"] as const).map((provider) => ({
    provider,
    source: "none",
    configured: false,
    enabled: false,
    client_id: "",
    has_secret: false,
    redirect_url: `https://kura.example.com/api/v1/auth/oauth/${provider}/callback`,
    issuer: "",
    name: "",
    trust_email: false,
    join: false,
    allowed_domains: [],
    ...overrides[provider],
  }));
}

describe("AdminSettings sign-in providers", () => {
  it("sets up Google, shows environment lock for GitHub, warns on OIDC issuer change, and removes saved provider", async () => {
    let providers = makeProviders({
      github: {
        source: "env",
        configured: true,
        enabled: true,
        client_id: "env-gh-id",
        has_secret: true,
      },
      oidc: {
        source: "db",
        configured: true,
        enabled: true,
        client_id: "oidc-id",
        has_secret: true,
        issuer: "https://id.example.com/realms/old",
        name: "Team ID",
      },
    });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => makeSettings(),
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => makeSettings(body),
      "GET /admin/settings/providers": () => providers,
      "PUT /admin/settings/providers/google": ({ body }: { body: Record<string, unknown> }) => {
        const current = providers.find((item) => item.provider === "google");
        if (!current) throw new Error("missing google fixture");
        const next: AuthProvider = {
          ...current,
          source: "db",
          configured: true,
          enabled: true,
          client_id: String(body.client_id ?? ""),
          has_secret: true,
        };
        providers = providers.map((item) => (item.provider === "google" ? next : item));
        return next;
      },
      "DELETE /admin/settings/providers/google": () => {
        const reset = makeProviders().find((item) => item.provider === "google");
        if (!reset) throw new Error("missing google fixture");
        providers = providers.map((item) => (item.provider === "google" ? reset : item));
        return undefined;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    // Set up Google inline and clear secret field after saving.
    const setUpGoogle = await screen.findByRole("button", { name: "Set up" });
    await actor.click(setUpGoogle);
    expect(
      screen.getByDisplayValue("https://kura.example.com/api/v1/auth/oauth/google/callback"),
    ).toBeInTheDocument();
    await actor.type(screen.getByLabelText("Client ID"), "google-id-1");
    await actor.type(screen.getByLabelText("Client secret"), "google-secret-1");
    await actor.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    expect(screen.getByLabelText("Client secret")).toHaveValue("");
    const putGoogle = calls.find(
      (c) => c.method === "PUT" && c.path === "/admin/settings/providers/google",
    );
    expect(putGoogle?.body).toEqual({
      client_id: "google-id-1",
      client_secret: "google-secret-1",
    });

    // Removing asks for confirmation and calls DELETE.
    await actor.click(screen.getByRole("button", { name: "Remove" }));
    const removeDialog = await screen.findByRole("alertdialog");
    await actor.click(within(removeDialog).getByRole("button", { name: "Remove provider" }));
    await waitFor(() =>
      expect(
        calls.some((c) => c.method === "DELETE" && c.path === "/admin/settings/providers/google"),
      ).toBe(true),
    );

    // GitHub set by environment is read-only (no Save or Remove buttons).
    await actor.click(screen.getByRole("button", { name: "View" }));
    expect(
      screen.getByText(
        "Configured by environment variables on the server. Change or remove those variables to edit this here.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByText("env-gh-id")).toBeInTheDocument();

    // Changing OIDC issuer shows re-linking warning and refuses saving without secret.
    await actor.click(screen.getByRole("button", { name: "Edit" }));
    const issuerInput = screen.getAllByLabelText("Issuer").at(-1);
    if (!issuerInput) throw new Error("missing issuer input");
    await actor.clear(issuerInput);
    await actor.type(issuerInput, "https://id.example.com/realms/new");
    expect(
      screen.getByText(
        "Changing the issuer means people linked to the previous server must link their account again. Their old link stays only until they link to the new server. Enter the client secret again.",
      ),
    ).toBeInTheDocument();
    const saveButton = screen.getAllByRole("button", { name: "Save" }).at(-1);
    if (!saveButton) throw new Error("missing save button");
    await actor.click(saveButton);
    expect(
      await screen.findByText(
        "Enter the client secret again when changing the issuer or client ID.",
      ),
    ).toBeInTheDocument();
    expect(
      calls.some((c) => c.method === "PUT" && c.path === "/admin/settings/providers/oidc"),
    ).toBe(false);
  });

  it("leaves provider toggles out of Save settings after setting up, toggling join, and removing a provider", async () => {
    let settings = makeSettings({ google: false, github: false, oidc: false, oidc_join: false });
    let providers = makeProviders({
      oidc: {
        source: "db",
        configured: true,
        enabled: true,
        client_id: "oidc-id",
        has_secret: true,
        issuer: "https://id.example.com/realms/team",
        name: "Team ID",
        join: true,
      },
    });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => settings,
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        settings = { ...settings, ...body };
        if (typeof body.oidc_join === "boolean") {
          providers = providers.map((item) =>
            item.provider === "oidc" ? { ...item, join: body.oidc_join as boolean } : item,
          );
        }
        return settings;
      },
      "GET /admin/settings/providers": () => providers,
      "PUT /admin/settings/providers/google": ({ body }: { body: Record<string, unknown> }) => {
        const next: AuthProvider = {
          provider: "google",
          source: "db",
          configured: true,
          enabled: true,
          client_id: String(body.client_id ?? ""),
          has_secret: true,
          redirect_url: "https://kura.example.com/api/v1/auth/oauth/google/callback",
          issuer: "",
          name: "",
          trust_email: false,
          join: false,
          allowed_domains: [],
        };
        providers = providers.map((item) => (item.provider === "google" ? next : item));
        settings = { ...settings, google: true };
        return next;
      },
      "DELETE /admin/settings/providers/google": () => {
        const reset = makeProviders().find((item) => item.provider === "google");
        if (!reset) throw new Error("missing google fixture");
        providers = providers.map((item) => (item.provider === "google" ? reset : item));
        settings = { ...settings, google: false };
        return undefined;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const nameInput = await screen.findByLabelText("Instance name");
    const saveSettingsButton = screen.getByRole("button", { name: "Save settings" });

    // 1. Set up Google, then save the main settings form.
    const setUpButtons = await screen.findAllByRole("button", { name: "Set up" });
    const setUpGoogle = setUpButtons[0];
    if (!setUpGoogle) throw new Error("missing google setup button");
    await actor.click(setUpGoogle);
    await actor.type(screen.getByLabelText("Client ID"), "google-id-1");
    await actor.type(screen.getByLabelText("Client secret"), "google-secret-1");
    await actor.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();

    await actor.clear(nameInput);
    await actor.type(nameInput, "Kura A");
    await actor.click(saveSettingsButton);
    await waitFor(() =>
      expect(
        calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings"),
      ).toHaveLength(1),
    );

    // 2. Switch off OIDC joining, then save the main settings form.
    await actor.click(screen.getByRole("button", { name: "Edit" }));
    await actor.click(
      await screen.findByLabelText("New people may join through Team ID", { exact: false }),
    );
    await waitFor(() =>
      expect(
        calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings"),
      ).toHaveLength(2),
    );
    expect(
      calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings")[1]?.body,
    ).toEqual({ oidc_join: false });

    await actor.clear(nameInput);
    await actor.type(nameInput, "Kura B");
    await actor.click(saveSettingsButton);
    await waitFor(() =>
      expect(
        calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings"),
      ).toHaveLength(3),
    );

    // 3. Remove Google (which was on), then save the main settings form.
    const removeButton = screen.getAllByRole("button", { name: "Remove" })[0];
    if (!removeButton) throw new Error("missing google remove button");
    await actor.click(removeButton);
    const removeDialog = await screen.findByRole("alertdialog");
    await actor.click(within(removeDialog).getByRole("button", { name: "Remove provider" }));
    await waitFor(() =>
      expect(
        calls.some((c) => c.method === "DELETE" && c.path === "/admin/settings/providers/google"),
      ).toBe(true),
    );

    await actor.clear(nameInput);
    await actor.type(nameInput, "Kura C");
    await actor.click(saveSettingsButton);
    await waitFor(() =>
      expect(
        calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings"),
      ).toHaveLength(4),
    );

    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    for (const index of [0, 2, 3]) {
      const body = patches[index]?.body as Record<string, unknown>;
      for (const field of ["google", "google_domains", "github", "oidc", "oidc_join"]) {
        expect(body).not.toHaveProperty(field);
      }
    }
    expect(patches[0]?.body).toMatchObject({ name: "Kura A" });
    expect(patches[2]?.body).toMatchObject({ name: "Kura B" });
    expect(patches[3]?.body).toMatchObject({ name: "Kura C" });
  });

  it("renders provider setup texts in Turkish", async () => {
    setLocale("tr");
    try {
      mockApi({
        "GET /instance": instance,
        "GET /me": makeAccount({ is_admin: true, locale: "tr" }),
        "GET /me/notifications": { unread: 0, items: [] },
        "GET /workspaces": [makeWorkspace()],
        "GET /workspaces/workspace-1/projects": [makeProject()],
        "GET /admin/settings": () => makeSettings(),
        "GET /admin/settings/providers": () => makeProviders(),
      });
      const actor = userEvent.setup();
      renderApp("/settings/admin/settings");

      expect(await screen.findByText("Giriş sağlayıcıları")).toBeInTheDocument();
      const setUpButton = (await screen.findAllByRole("button", { name: "Kur" })).at(2);
      if (!setUpButton) throw new Error("missing oidc setup button");
      await actor.click(setUpButton);
      expect(screen.getByLabelText("Issuer")).toBeInTheDocument();
      expect(screen.getByLabelText("Düğme adı")).toBeInTheDocument();
      expect(
        screen.getByLabelText("Bu sunucudaki e-posta adreslerine güven", { exact: false }),
      ).toBeInTheDocument();
    } finally {
      setLocale("en");
    }
  });

  it("saves allowed Google domains for env-configured Google and omits them from Save settings", async () => {
    let settings = makeSettings({ google: true, google_domains: ["acme.example"] });
    let providers = makeProviders({
      google: {
        source: "env",
        configured: true,
        enabled: true,
        client_id: "env-g-id",
        has_secret: true,
        allowed_domains: ["acme.example"],
      },
    });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => settings,
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        settings = { ...settings, ...body };
        if (Array.isArray(body.google_domains)) {
          providers = providers.map((item) =>
            item.provider === "google"
              ? { ...item, allowed_domains: body.google_domains as string[] }
              : item,
          );
        }
        return settings;
      },
      "GET /admin/settings/providers": () => providers,
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    await actor.click(await screen.findByRole("button", { name: "View" }));
    const domainsInput = screen.getByLabelText("Allowed domains for new accounts");
    expect(domainsInput).toHaveValue("acme.example");
    await actor.type(domainsInput, "\nbeta.example, gamma.example");
    await actor.click(screen.getByRole("button", { name: "Save domains" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();

    const firstPatch = calls.find((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(firstPatch?.body).toEqual({
      google_domains: ["acme.example", "beta.example", "gamma.example"],
    });

    // Main settings save omits google_domains so it never overwrites the domains list.
    const nameInput = screen.getByLabelText("Instance name");
    await actor.type(nameInput, " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    await waitFor(() =>
      expect(
        calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings"),
      ).toHaveLength(2),
    );
    const secondPatch = calls.filter(
      (c) => c.method === "PATCH" && c.path === "/admin/settings",
    )[1];
    expect(secondPatch?.body).not.toHaveProperty("google_domains");
  });

  it("renders allowed Google domains in Turkish", async () => {
    setLocale("tr");
    try {
      mockApi({
        "GET /instance": instance,
        "GET /me": makeAccount({ is_admin: true, locale: "tr" }),
        "GET /me/notifications": { unread: 0, items: [] },
        "GET /workspaces": [makeWorkspace()],
        "GET /workspaces/workspace-1/projects": [makeProject()],
        "GET /admin/settings": () =>
          makeSettings({ google: true, google_domains: ["acme.example"] }),
        "GET /admin/settings/providers": () =>
          makeProviders({
            google: {
              source: "env",
              configured: true,
              enabled: true,
              client_id: "env-g-id",
              has_secret: true,
              allowed_domains: ["acme.example"],
            },
          }),
      });
      const actor = userEvent.setup();
      renderApp("/settings/admin/settings");
      await actor.click(
        (await screen.findAllByRole("button", { name: "Göster" }))[0] as HTMLElement,
      );
      expect(
        await screen.findByLabelText("Yeni hesaplar için izinli alan adları"),
      ).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Alan adlarını kaydet" })).toBeInTheDocument();
    } finally {
      setLocale("en");
    }
  });
});

describe("AdminSettings receiving project", () => {
  it("offers only writable non-archived projects and saves the choice or none", async () => {
    let current = makeSettings();
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [
        makeProject({ id: "p-write", key: "KUR", name: "Kura", access: "manage" }),
        makeProject({ id: "p-read", key: "RO", name: "Read only", access: "read" }),
        makeProject({
          id: "p-arch",
          key: "OLD",
          name: "Archived",
          access: "manage",
          archived_at: 123,
        }),
      ],
      "GET /admin/settings": () => current,
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = {
          ...current,
          ...body,
          reports_enabled: Boolean(body.reports_project_id ?? current.reports_project_id),
          reports_reason: "",
        };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const picker = await screen.findByRole("combobox", { name: "Project for reports" });
    await actor.click(picker);
    expect(await screen.findByRole("option", { name: "None (off)" })).toBeVisible();
    expect(screen.getByRole("option", { name: "Kura (KUR)" })).toBeVisible();
    expect(screen.queryByRole("option", { name: /Read only/ })).toBeNull();
    expect(screen.queryByRole("option", { name: /Archived/ })).toBeNull();

    await actor.click(screen.getByRole("option", { name: "Kura (KUR)" }));
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();

    const firstPatch = calls.find((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(firstPatch?.body).toMatchObject({ reports_project_id: "p-write" });
    expect(firstPatch?.body).not.toHaveProperty("reports_enabled");
    expect(firstPatch?.body).not.toHaveProperty("reports_reason");

    // Editing another field does not re-send reports_project_id.
    await actor.type(screen.getByLabelText("Instance name"), " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(2);
    expect(patches[1]?.body).not.toHaveProperty("reports_project_id");
  });

  it("shows why reporting turned off when the configured project is unavailable", async () => {
    let current = makeSettings({
      reports_project_id: "gone-project",
      reports_enabled: false,
      reports_reason: "The receiving project was deleted",
    });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = { ...current, ...body };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    expect(await screen.findByText("The receiving project was deleted")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Project for reports" })).toHaveTextContent(
      "Current project (off)",
    );
    expect(screen.queryByRole("button", { name: "Turn reporting back on" })).toBeNull();

    // Unrelated saves keep working without sending the unavailable project ID.
    await actor.type(screen.getByLabelText("Instance name"), " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    const patch = calls.find((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patch?.body).not.toHaveProperty("reports_project_id");
  });

  it("lets a writable admin turn reporting back on for the same project without sending it on unrelated saves", async () => {
    const reason = "The person who chose the receiving project left or was disabled";
    let current = makeSettings({
      reports_project_id: "p-write",
      reports_enabled: false,
      reports_reason: reason,
    });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [
        makeProject({ id: "p-write", key: "KUR", name: "Kura", access: "manage" }),
      ],
      "GET /admin/settings": () => current,
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        const takesOver = "reports_project_id" in body;
        current = {
          ...current,
          ...body,
          ...(takesOver ? { reports_enabled: true, reports_reason: "" } : {}),
        };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    expect(await screen.findByText(reason)).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Project for reports" })).toHaveTextContent(
      "Kura (KUR)",
    );
    const reenableButton = await screen.findByRole("button", { name: "Turn reporting back on" });

    // Saving an unrelated field does not silently take over the receiving project.
    const nameInput = screen.getByLabelText("Instance name");
    await actor.type(nameInput, " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    const firstPatch = calls.find((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(firstPatch?.body).not.toHaveProperty("reports_project_id");
    expect(screen.getByText(reason)).toBeInTheDocument();

    // Unsaved edits stay intact when turning reporting back on.
    await actor.type(nameInput, " 2");
    await actor.click(reenableButton);
    expect(await screen.findByText("Reporting is back on.")).toBeInTheDocument();
    expect(screen.queryByText(reason)).toBeNull();
    expect(screen.queryByRole("button", { name: "Turn reporting back on" })).toBeNull();
    expect(nameInput).toHaveValue("Kura HQ 2");

    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(2);
    expect(patches[1]?.body).toEqual({ reports_project_id: "p-write" });
  });
});

describe("AdminSettings job step retention", () => {
  it("saves a higher value without asking and omits job_steps_days on unrelated saves", async () => {
    let current = makeSettings({ job_steps_days: 30 });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = { ...current, ...body };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    expect(input).toHaveValue(30);
    expect(
      screen.getByText(
        "Job steps and finished builds older than this are deleted and cannot be restored. 1 to 3650 days.",
      ),
    ).toBeInTheDocument();

    // Unrelated saves omit job_steps_days.
    await actor.type(screen.getByLabelText("Instance name"), " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();

    // Raising the value saves directly without confirmation.
    await actor.clear(input);
    await actor.type(input, "90");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(90);

    // Another unrelated save does not re-send job_steps_days.
    await actor.type(screen.getByLabelText("Instance name"), " 2");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();

    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(3);
    expect(patches[0]?.body).not.toHaveProperty("job_steps_days");
    expect(patches[1]?.body).toMatchObject({ job_steps_days: 90 });
    expect(patches[2]?.body).not.toHaveProperty("job_steps_days");
  });

  it("asks before lowering, keeps input on cancel, saves on confirm, and shows save failures in the dialog", async () => {
    let current = makeSettings({ job_steps_days: 30 });
    let failNext = true;
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        if (failNext) {
          failNext = false;
          return problem(500, "unknown", "Database busy");
        }
        current = { ...current, ...body };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const nameInput = await screen.findByLabelText("Instance name");
    const input = screen.getByLabelText("Keep the steps of agent jobs (days)");
    await actor.type(nameInput, " HQ");
    await actor.clear(input);
    await actor.type(input, "14");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));

    const firstDialog = await screen.findByRole("alertdialog");
    expect(within(firstDialog).getByText("Keep job steps for 14 days?")).toBeInTheDocument();
    expect(
      within(firstDialog).getByText(
        "This is lower than 30 days. Job steps and finished builds older than 14 days will be deleted and cannot be restored.",
      ),
    ).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);

    // Canceling sends nothing and keeps the typed edits.
    await actor.click(within(firstDialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(14);
    expect(nameInput).toHaveValue("Kura HQ");
    expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);

    // Confirming when the server fails keeps the dialog open with the error.
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    const retryDialog = await screen.findByRole("alertdialog");
    await actor.click(within(retryDialog).getByRole("button", { name: "Save and shorten" }));
    expect(await within(retryDialog).findByText("Database busy")).toBeInTheDocument();
    expect(input).toHaveValue(14);

    // Canceling after a failure clears the stale error outside the dialog.
    await actor.click(within(retryDialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByText("Database busy")).toBeNull();
    expect(input).toHaveValue(14);

    // Confirming succeeds, closes the dialog, shows Saved, and updates the baseline.
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    const finalDialog = await screen.findByRole("alertdialog");
    await actor.click(within(finalDialog).getByRole("button", { name: "Save and shorten" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(14);

    // Lowering again compares against the new saved value (14), using singular day wording at 1.
    await actor.clear(input);
    await actor.type(input, "1");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    const oneDayDialog = await screen.findByRole("alertdialog");
    expect(within(oneDayDialog).getByText("Keep job steps for 1 day?")).toBeInTheDocument();
    expect(
      within(oneDayDialog).getByText(
        "This is lower than 14 days. Job steps and finished builds older than 1 day will be deleted and cannot be restored.",
      ),
    ).toBeInTheDocument();

    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(2);
    expect(patches[1]?.body).toMatchObject({ name: "Kura HQ", job_steps_days: 14 });
  });

  it("shows an error at the field and sends nothing for empty, decimal, or out-of-range values", async () => {
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => makeSettings({ job_steps_days: 30 }),
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": () => makeSettings(),
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    const saveButton = screen.getByRole("button", { name: "Save settings" });

    for (const invalid of ["", "0", "3651", "1.5", "-5"]) {
      await actor.clear(input);
      if (invalid) await actor.type(input, invalid);
      await actor.click(saveButton);
      expect(await screen.findByRole("alert")).toHaveTextContent(
        "Enter a whole number from 1 to 3650.",
      );
      expect(input).toHaveAttribute("aria-invalid", "true");
      expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);
    }

    // Returning to the saved value clears the error and does not send job_steps_days.
    await actor.clear(input);
    await actor.type(input, "30");
    expect(input).toHaveAttribute("aria-invalid", "false");
    expect(screen.queryByRole("alert")).toBeNull();
    await actor.click(saveButton);
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    const patch = calls.find((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patch?.body).not.toHaveProperty("job_steps_days");
  });

  it("fetches the latest job_steps_days before deciding to ask and omits it on unrelated saves", async () => {
    let getCount = 0;
    let current = makeSettings({ job_steps_days: 30 });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => {
        getCount += 1;
        if (getCount === 1) return current;
        if (getCount === 2) {
          current = { ...current, job_steps_days: 80 };
          return current;
        }
        current = { ...current, job_steps_days: 90 };
        return current;
      },
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = { ...current, ...body };
        return current;
      },
    });
    const actor = userEvent.setup();
    const { queryClient } = renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    expect(input).toHaveValue(30);

    // Background refetch updates the cache to 80 while the mounted form still shows 30.
    await queryClient.refetchQueries({ queryKey: keys.adminSettings });
    expect(getCount).toBe(2);
    expect(input).toHaveValue(30);

    // Typing 60 reads the server's 90 (not the mounted 30 or cached 80) and asks with 90.
    await actor.clear(input);
    await actor.type(input, "60");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));

    const dialog = await screen.findByRole("alertdialog");
    expect(getCount).toBe(3);
    expect(within(dialog).getByText("Keep job steps for 60 days?")).toBeInTheDocument();
    expect(
      within(dialog).getByText(
        "This is lower than 90 days. Job steps and finished builds older than 60 days will be deleted and cannot be restored.",
      ),
    ).toBeInTheDocument();
    expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);

    // Canceling keeps the typed value and sends nothing.
    await actor.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(60);
    expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);

    // Confirming sends 60.
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    const confirmDialog = await screen.findByRole("alertdialog");
    await actor.click(within(confirmDialog).getByRole("button", { name: "Save and shorten" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(1);
    expect(patches[0]?.body).toMatchObject({ job_steps_days: 60 });
  });

  it("omits job_steps_days on an unrelated save even after the server changed it", async () => {
    let current = makeSettings({ job_steps_days: 30 });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = { ...current, ...body };
        return current;
      },
    });
    const actor = userEvent.setup();
    const { queryClient } = renderApp("/settings/admin/settings");

    const nameInput = await screen.findByLabelText("Instance name");
    const input = screen.getByLabelText("Keep the steps of agent jobs (days)");
    expect(input).toHaveValue(30);

    current = { ...current, job_steps_days: 90 };
    await queryClient.refetchQueries({ queryKey: keys.adminSettings });
    expect(input).toHaveValue(30);

    await actor.type(nameInput, " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(90);

    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(1);
    expect(patches[0]?.body).toMatchObject({ name: "Kura HQ" });
    expect(patches[0]?.body).not.toHaveProperty("job_steps_days");
  });

  it("shows the read error and saves nothing when checking current job_steps_days fails", async () => {
    let failRead = false;
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => {
        if (failRead) return problem(500, "unknown", "Settings unavailable");
        return makeSettings({ job_steps_days: 30 });
      },
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": () => makeSettings(),
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    failRead = true;
    await actor.clear(input);
    await actor.type(input, "60");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));

    expect(await screen.findByText("Settings unavailable")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(60);
    expect(calls.filter((c) => c.method === "PATCH")).toHaveLength(0);
  });

  it("updates untouched job_steps_days when turning reporting back on", async () => {
    let current = makeSettings({
      job_steps_days: 30,
      reports_project_id: "p-write",
      reports_enabled: false,
      reports_reason: "The person who chose the receiving project left or was disabled",
    });
    const calls = mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [
        makeProject({ id: "p-write", key: "KUR", name: "Kura", access: "manage" }),
      ],
      "GET /admin/settings": () => current,
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        current = {
          ...current,
          ...body,
          ...(body.reports_project_id
            ? { reports_enabled: true, reports_reason: "", job_steps_days: 90 }
            : {}),
        };
        return current;
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    expect(input).toHaveValue(30);
    await actor.click(await screen.findByRole("button", { name: "Turn reporting back on" }));
    expect(await screen.findByText("Reporting is back on.")).toBeInTheDocument();
    expect(input).toHaveValue(90);

    await actor.type(screen.getByLabelText("Instance name"), " HQ");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    const patches = calls.filter((c) => c.method === "PATCH" && c.path === "/admin/settings");
    expect(patches).toHaveLength(2);
    expect(patches[1]?.body).not.toHaveProperty("job_steps_days");
  });

  it("ignores Escape while the confirmed save runs and shows Saved on success", async () => {
    let current = makeSettings({ job_steps_days: 30 });
    const deferred: { finish: ((value: AdminSettings) => void) | null } = { finish: null };
    let patchStarted = false;
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": ({ body }: { body: Record<string, unknown> }) => {
        patchStarted = true;
        return new Promise<AdminSettings>((resolve) => {
          deferred.finish = (value) => {
            current = { ...value, ...body };
            resolve(current);
          };
        });
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    await actor.clear(input);
    await actor.type(input, "14");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));

    const dialog = await screen.findByRole("alertdialog");
    await actor.click(within(dialog).getByRole("button", { name: "Save and shorten" }));
    await waitFor(() => expect(patchStarted).toBe(true));

    await actor.keyboard("{Escape}");
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();

    deferred.finish?.(current);
    expect(await screen.findByText("Saved")).toBeInTheDocument();
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(input).toHaveValue(14);
  });

  it("ignores Escape while the confirmed save runs and shows the error inside the dialog on failure", async () => {
    const current = makeSettings({ job_steps_days: 30 });
    const deferred: { finish: (() => void) | null } = { finish: null };
    let patchStarted = false;
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/settings": () => current,
      "GET /admin/settings/providers": () => makeProviders(),
      "PATCH /admin/settings": () => {
        patchStarted = true;
        return new Promise<unknown>((resolve) => {
          deferred.finish = () => resolve(problem(500, "unknown", "Database busy"));
        });
      },
    });
    const actor = userEvent.setup();
    renderApp("/settings/admin/settings");

    const input = await screen.findByLabelText("Keep the steps of agent jobs (days)");
    await actor.clear(input);
    await actor.type(input, "14");
    await actor.click(screen.getByRole("button", { name: "Save settings" }));

    const dialog = await screen.findByRole("alertdialog");
    await actor.click(within(dialog).getByRole("button", { name: "Save and shorten" }));
    await waitFor(() => expect(patchStarted).toBe(true));

    await actor.keyboard("{Escape}");
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();

    deferred.finish?.();
    expect(await within(dialog).findByText("Database busy")).toBeInTheDocument();
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
    expect(input).toHaveValue(14);

    // Once the failed save finishes, Escape can close the dialog and clears the stale error.
    await actor.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.queryByText("Database busy")).toBeNull();
  });

  it("renders the field, error, and confirmation dialog in Turkish", async () => {
    setLocale("tr");
    try {
      mockApi({
        "GET /instance": instance,
        "GET /me": makeAccount({ is_admin: true, locale: "tr" }),
        "GET /me/notifications": { unread: 0, items: [] },
        "GET /workspaces": [makeWorkspace()],
        "GET /workspaces/workspace-1/projects": [makeProject()],
        "GET /admin/settings": () => makeSettings({ job_steps_days: 30 }),
        "GET /admin/settings/providers": () => makeProviders(),
        "PATCH /admin/settings": () => makeSettings(),
      });
      const actor = userEvent.setup();
      renderApp("/settings/admin/settings");

      const input = await screen.findByLabelText("Agent job adımlarını sakla (gün)");
      expect(
        screen.getByText(
          "Bundan eski job adımları ve biten build'ler silinir ve geri alınamaz. 1 ile 3650 gün arası.",
        ),
      ).toBeInTheDocument();

      await actor.clear(input);
      await actor.type(input, "0");
      await actor.click(screen.getByRole("button", { name: "Ayarları kaydet" }));
      expect(await screen.findByRole("alert")).toHaveTextContent(
        "1 ile 3650 arasında bir tam sayı gir.",
      );

      await actor.clear(input);
      await actor.type(input, "7");
      await actor.click(screen.getByRole("button", { name: "Ayarları kaydet" }));
      const dialog = await screen.findByRole("alertdialog");
      expect(within(dialog).getByText("Job adımları 7 gün saklansın mı?")).toBeInTheDocument();
      expect(
        within(dialog).getByText(
          "Bu, önceki 30 günden daha düşük. 7 günden eski job adımları ve biten build'ler silinir ve geri alınamaz.",
        ),
      ).toBeInTheDocument();
      expect(within(dialog).getByRole("button", { name: "Kaydet ve kısalt" })).toBeInTheDocument();
    } finally {
      setLocale("en");
    }
  });
});

function makeSystem(version: string, autoOverrides: Partial<AutoUpdateStatus> = {}): System {
  return {
    checked_at: Date.UTC(2026, 11, 30, 12, 0),
    version,
    go_version: "go1.27.5",
    uptime_seconds: 3600,
    memory_bytes: 64 * 1024 * 1024,
    live_connections: 1,
    database: {
      ok: true,
      engine: "sqlite",
      version: "3.46.0",
      migrations: 10,
      size_bytes: 1024,
      latency_ms: 1,
    },
    storage: {
      ok: true,
      backend: "disk",
      bucket: "",
      files_bytes: 0,
      free_bytes: 10 * 1024 * 1024 * 1024,
      last_backup_at: null,
      backups: [],
    },
    jobs: { waiting: 0, failed: 0 },
    webhooks: { waiting: 0, failed: 0 },
    email: { configured: false },
    sign_in: {
      password: true,
      google: false,
      github: false,
      oidc: false,
      registration: "closed",
    },
    update: {
      state: "current",
      version: "",
      url: "",
      released_at: null,
      security: false,
      checked_at: Date.UTC(2026, 11, 30, 11, 55),
    },
    auto_update: {
      mode: "minor",
      wait_hours: 24,
      quiet_start: "",
      quiet_end: "",
      quiet_tz: "UTC",
      paused: false,
      last_next_at: Date.UTC(2026, 11, 30, 11, 55),
      last_action: "nothing",
      last_reason: "up_to_date",
      last_candidate: "",
      wait_until: null,
      approved_version: "",
      install_now_version: "",
      bad_signature: null,
      reports: [],
      ...autoOverrides,
    },
  };
}

describe("AdminSystem automatic updates", () => {
  it("shows ready and Install now only for a newer candidate", async () => {
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/system": () =>
        makeSystem("2.6.0", {
          last_action: "install",
          last_reason: "",
          last_candidate: "2.6.1",
        }),
    });
    renderApp("/settings/admin/system");

    expect(await screen.findByText("Ready to install 2.6.1")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Install 2.6.1 now" })).toBeInTheDocument();
  });

  it("hides Install now when the candidate is not newer than the running version", async () => {
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/system": () =>
        makeSystem("2.6.1", {
          last_action: "wait",
          last_reason: "failed_before",
          last_candidate: "2.6.1",
        }),
    });
    renderApp("/settings/admin/system");

    expect(await screen.findByText("2.6.1 failed before")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Install 2.6.1 now" })).toBeNull();
  });

  it("shows Install now for a rolled-back newer candidate", async () => {
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/system": () =>
        makeSystem("2.6.0", {
          last_action: "wait",
          last_reason: "rolled_back",
          last_candidate: "2.6.1",
        }),
    });
    renderApp("/settings/admin/system");

    expect(await screen.findByText("2.6.1 was rolled back before")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Install 2.6.1 now" })).toBeInTheDocument();
  });

  it("shows running update without an Install now button", async () => {
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/system": () =>
        makeSystem("2.6.0", {
          last_action: "installing",
          last_reason: "",
          last_candidate: "2.6.1",
        }),
    });
    renderApp("/settings/admin/system");

    expect(await screen.findByText("Update to 2.6.1 is running")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Install .* now/ })).toBeNull();
  });

  it("shows watching status with automatic rollback note and no button", async () => {
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/system": () =>
        makeSystem("2.6.1", {
          last_action: "watching",
          last_reason: "",
          last_candidate: "2.6.1",
        }),
    });
    renderApp("/settings/admin/system");

    expect(
      await screen.findByText(
        "2.6.1 is running and being watched. Kura rolls back automatically if it is not healthy.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Install .* now/ })).toBeNull();
  });

  it("renders installing and watching statuses in Turkish", async () => {
    setLocale("tr");
    try {
      let action: "installing" | "watching" = "installing";
      mockApi({
        "GET /instance": instance,
        "GET /me": makeAccount({ is_admin: true, locale: "tr" }),
        "GET /me/notifications": { unread: 0, items: [] },
        "GET /workspaces": [makeWorkspace()],
        "GET /workspaces/workspace-1/projects": [makeProject()],
        "GET /admin/system": () =>
          makeSystem(action === "watching" ? "2.6.1" : "2.6.0", {
            last_action: action,
            last_reason: "",
            last_candidate: "2.6.1",
          }),
      });
      const { queryClient } = renderApp("/settings/admin/system");

      expect(await screen.findByText("2.6.1 güncellemesi sürüyor")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /şimdi kur/ })).toBeNull();

      action = "watching";
      await queryClient.refetchQueries({ queryKey: keys.adminSystem });
      expect(
        await screen.findByText(
          "2.6.1 çalışıyor ve izleniyor. Sağlıklı kalmazsa Kura kendiliğinden önceki sürüme döner.",
        ),
      ).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: /şimdi kur/ })).toBeNull();
    } finally {
      setLocale("en");
    }
  });
});

function makeBackupCheck(overrides: Partial<BackupCheck> = {}): BackupCheck {
  return {
    archive: "kura-nightly-2026-12-30.tar.gz",
    checked_at: Date.UTC(2026, 11, 30, 3, 46),
    state: "good",
    error: "",
    issues: 12,
    pages: 4,
    files: 2,
    skipped: ["load"],
    ...overrides,
  };
}

function makeBackupPlace(overrides: Partial<BackupPlace> = {}): BackupPlace {
  return {
    place: "disk",
    name: "/backups",
    last_success_at: Date.UTC(2026, 11, 30, 3, 46),
    last_error: "",
    last_error_at: null,
    problem: "",
    check: makeBackupCheck(),
    ...overrides,
  };
}

describe("AdminSystem nightly backup checks", () => {
  it("shows an old unloaded check quietly while waiting for the next nightly check", async () => {
    const sys = makeSystem("2.6.3");
    sys.storage.backups = [
      makeBackupPlace({
        problem: "",
        check: makeBackupCheck({ skipped: ["load", "rows"] }),
      }),
    ];
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/system": () => sys,
    });
    renderApp("/settings/admin/system");

    const waiting = await screen.findByText(
      "The last check did not load the dump into a database yet. The next nightly check will.",
    );
    expect(waiting).toHaveClass("text-muted-foreground");
    expect(waiting).not.toHaveClass("text-destructive");
    expect(
      screen.getByText("Not checked: the number of rows, which this backup does not tell"),
    ).toHaveClass("text-muted-foreground");
    expect(screen.queryByText(/no room or no time/)).toBeNull();
    expect(screen.queryByText(/more than 36 hours/)).toBeNull();
  });

  it("shows the unloaded check in red once problem is unchecked or the check itself failed", async () => {
    let place = makeBackupPlace({ problem: "unchecked" });
    const sys = makeSystem("2.6.3");
    mockApi({
      "GET /instance": instance,
      "GET /me": makeAccount({ is_admin: true }),
      "GET /me/notifications": { unread: 0, items: [] },
      "GET /workspaces": [makeWorkspace()],
      "GET /workspaces/workspace-1/projects": [makeProject()],
      "GET /admin/system": () => ({ ...sys, storage: { ...sys.storage, backups: [place] } }),
    });
    const { queryClient } = renderApp("/settings/admin/system");

    const red = await screen.findByText(
      "Not checked: the dump of the database was read, not loaded into a database (no room or no time, or checked by an older version)",
    );
    expect(red).toHaveClass("text-destructive");
    expect(screen.queryByText(/The next nightly check will/)).toBeNull();
    expect(screen.queryByText(/more than 36 hours/)).toBeNull();

    place = makeBackupPlace({
      problem: "unchecked",
      check: makeBackupCheck({
        state: "unchecked",
        error: "the dump was not loaded into a database: not enough free disk space",
      }),
    });
    await queryClient.refetchQueries({ queryKey: keys.adminSystem });
    const failed = await screen.findByText(/not enough free disk space/);
    expect(failed).toHaveClass("text-destructive");
  });

  it("renders waiting and expired unloaded checks in Turkish", async () => {
    setLocale("tr");
    try {
      let problem: BackupPlace["problem"] = "";
      const sys = makeSystem("2.6.3");
      mockApi({
        "GET /instance": instance,
        "GET /me": makeAccount({ is_admin: true, locale: "tr" }),
        "GET /me/notifications": { unread: 0, items: [] },
        "GET /workspaces": [makeWorkspace()],
        "GET /workspaces/workspace-1/projects": [makeProject()],
        "GET /admin/system": () => ({
          ...sys,
          storage: { ...sys.storage, backups: [makeBackupPlace({ problem })] },
        }),
      });
      const { queryClient } = renderApp("/settings/admin/system");

      const waiting = await screen.findByText(
        "Son kontrol dump'ı henüz bir database'e yüklemedi. Bir sonraki gecelik kontrol yükleyecek.",
      );
      expect(waiting).toHaveClass("text-muted-foreground");
      expect(waiting).not.toHaveClass("text-destructive");

      problem = "unchecked";
      await queryClient.refetchQueries({ queryKey: keys.adminSystem });
      const red = await screen.findByText(
        "Kontrol edilmedi: database dump'ı okundu ama bir database'e yüklenmedi (yer veya zaman kalmadı ya da eski bir sürüm kontrol etti)",
      );
      expect(red).toHaveClass("text-destructive");
    } finally {
      setLocale("en");
    }
  });
});
