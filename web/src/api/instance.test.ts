import { setLocale } from "@/i18n";
import { providerText } from "./instance";

const keys = [
  "auth.signIn.continueWith",
  "settings.security.link",
  "settings.security.unlink",
  "settings.security.unlinkHint",
  "settings.instance.oidc",
  "settings.instance.oidcJoin",
] as const;

describe("providerText", () => {
  it("uses the name that the server was given, and those of the known ones", () => {
    expect(keys.map((key) => providerText(key, "oidc", "Nova ID"))).toEqual([
      "Continue with Nova ID",
      "Link Nova ID",
      "Unlink Nova ID",
      "You can no longer sign in with Nova ID.",
      "Sign in with Nova ID",
      "New people may join through Nova ID",
    ]);
    expect(providerText(keys[0], "github", "")).toBe("Continue with GitHub");
  });

  it("does not put general words where a name would stand", () => {
    expect(keys.map((key) => providerText(key, "oidc", ""))).toEqual([
      "Continue with single sign-on",
      "Link single sign-on",
      "Unlink single sign-on",
      "You can no longer use single sign-on.",
      "Single sign-on",
      "New people may join through single sign-on",
    ]);
    setLocale("tr");
    expect(keys.map((key) => providerText(key, "oidc"))).toEqual([
      "Single sign-on ile devam et",
      "Single sign-on hesabını bağla",
      "Single sign-on bağlantısını kaldır",
      "Artık single sign-on ile giriş yapamayacaksın.",
      "Single sign-on",
      "Yeni kişiler single sign-on ile katılabilir",
    ]);
  });
});
