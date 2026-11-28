import { describe, expect, it } from "vitest";

import { FLEET_STEPS, WORKSPACE_STEPS, type TourStep } from "./onboarding-tour";

describe("OnboardingTour Steps", () => {
  it("defines valid fleet onboarding steps covering all core areas", () => {
    expect(FLEET_STEPS.length).toBeGreaterThanOrEqual(4);

    const stepIds = FLEET_STEPS.map((s) => s.id);
    expect(stepIds).toContain("switcher");
    expect(stepIds).toContain("add-worker");
    expect(stepIds).toContain("runs");
    expect(stepIds).toContain("cards");
    expect(stepIds).toContain("quotas");

    for (const step of FLEET_STEPS) {
      assertValidStep(step);
    }
  });

  it("defines valid workspace onboarding steps covering tabs, rail, terminal, controls", () => {
    expect(WORKSPACE_STEPS.length).toBeGreaterThanOrEqual(3);

    const stepIds = WORKSPACE_STEPS.map((s) => s.id);
    expect(stepIds).toContain("tabs");
    expect(stepIds).toContain("rail");
    expect(stepIds).toContain("terminal");
    expect(stepIds).toContain("controls");

    for (const step of WORKSPACE_STEPS) {
      assertValidStep(step);
    }
  });

  it("ensures target selectors are well-formed CSS selectors", () => {
    const allSteps = [...FLEET_STEPS, ...WORKSPACE_STEPS];
    for (const step of allSteps) {
      expect(step.targetSelector.length).toBeGreaterThan(0);
      // Valid selector syntax test via document.createDocumentFragment if in DOM,
      // or pattern check
      expect(
        step.targetSelector.startsWith("[data-testid=") ||
          step.targetSelector.startsWith(".") ||
          step.targetSelector.includes(","),
      ).toBe(true);
    }
  });
});

function assertValidStep(step: TourStep) {
  expect(step.id).toBeTruthy();
  expect(step.title).toBeTruthy();
  expect(step.badge).toBeTruthy();
  expect(step.description).toBeTruthy();
  expect(step.targetSelector).toBeTruthy();
}
