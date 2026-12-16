import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { avatarTextColor, PersonAvatar } from "./PersonAvatar";

describe("avatarTextColor", () => {
  it("picks dark Tideline Abyss text for light brand colors and white for dark brand colors", () => {
    expect(avatarTextColor("#0ea5e9")).toBe("#0D1B1E");
    expect(avatarTextColor("#f59e0b")).toBe("#0D1B1E");
    expect(avatarTextColor("#fff")).toBe("#0D1B1E");
    expect(avatarTextColor("rgb(14, 165, 233)")).toBe("#0D1B1E");
    expect(avatarTextColor("#0f172a")).toBe("#FFFFFF");
    expect(avatarTextColor("not-a-color")).toBe("#FFFFFF");
  });
});

describe("PersonAvatar", () => {
  it("renders initials with adaptive foreground color or photo when URL is present", () => {
    const { rerender } = render(<PersonAvatar name="Harbormaster Alex" photoUrl={null} brand="#0ea5e9" size="sm" />);
    const badge = screen.getByRole("img", { name: "No photo of Harbormaster Alex" });
    expect(badge).toHaveTextContent("HA");
    expect(badge).toHaveStyle({ background: "rgb(14, 165, 233)", color: "rgb(13, 27, 30)" });

    rerender(<PersonAvatar name="Harbormaster Alex" photoUrl="/me/photo/image?size=thumb&v=1" brand="#0f172a" size="md" />);
    const photo = screen.getByRole("img", { name: "Photo of Harbormaster Alex" });
    expect(photo).toHaveAttribute("src", "/me/photo/image?size=thumb&v=1");
  });
});
