import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { UserAvatar } from "./user-avatar";

describe("UserAvatar", () => {
  it("shows the owner initial badge for agents with an owner across logo, picture, and letters", () => {
    const { container, rerender } = render(
      <UserAvatar
        size="sm"
        user={{
          name: "Claude Code",
          kind: "agent",
          avatar_file_id: null,
          owner_name: "Emre Şimşek",
          program: "claude code",
        }}
      />,
    );
    expect(screen.getByRole("img", { name: "Claude Code · Emre Şimşek (Agent)" })).toBeVisible();
    expect(container.querySelector('[data-slot="owner-badge"]')).toHaveTextContent("E");

    rerender(
      <UserAvatar
        size="sm"
        user={{
          name: "Builder",
          kind: "agent",
          avatar_file_id: "file-1",
          owner_name: "Ada Stone",
          program: null,
        }}
      />,
    );
    expect(container.querySelector('[data-slot="owner-badge"]')).toHaveTextContent("A");

    rerender(
      <UserAvatar
        size="xs"
        user={{
          name: "Helper",
          kind: "agent",
          avatar_file_id: null,
          owner_name: "Ada Stone",
          program: null,
        }}
      />,
    );
    expect(container.querySelector('[data-slot="owner-badge"]')).toHaveTextContent("A");
  });

  it("shows no owner badge for humans or agents without an owner", () => {
    const { container, rerender } = render(
      <UserAvatar
        size="sm"
        user={{
          name: "Ada Stone",
          kind: "human",
          avatar_file_id: null,
          owner_name: "Someone",
          program: null,
        }}
      />,
    );
    expect(container.querySelector('[data-slot="owner-badge"]')).toBeNull();

    rerender(
      <UserAvatar
        size="sm"
        user={{
          name: "Claude Code",
          kind: "agent",
          avatar_file_id: null,
          owner_name: null,
          program: "claude code",
        }}
      />,
    );
    expect(container.querySelector('[data-slot="owner-badge"]')).toBeNull();
  });
});
