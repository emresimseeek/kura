import { setLocale } from "@/i18n";
import { providerText } from "./instance";

describe("providerText", () => {
  afterEach(() => setLocale("en"));

  it("uses the name that the server was given, and those of the known ones", () => {
    expect(providerText("auth.signIn.continueWith", "oidc", "Nova ID")).toBe(
      "Continue with Nova ID",
    );
    expect(providerText("settings.instance.oidc", "oidc", "Nova ID")).toBe("Sign in with Nova ID");
    expect(providerText("auth.signIn.continueWith", "github", "")).toBe("Continue with GitHub");
  });

  it("does not put general words where a name would stand", () => {
    expect(providerText("auth.signIn.continueWith", "oidc", "")).toBe(
      "Continue with single sign-on",
    );
    expect(providerText("settings.instance.oidc", "oidc", "")).toBe("Single sign-on");
    setLocale("tr");
    expect(providerText("auth.signIn.continueWith", "oidc")).toBe("Single sign-on ile devam et");
    expect(providerText("settings.instance.oidc", "oidc")).toBe("Single sign-on");
  });
});
