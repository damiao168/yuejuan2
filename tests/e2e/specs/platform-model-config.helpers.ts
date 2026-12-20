import { expect, type Locator } from "@playwright/test";

export async function selectHighlightedOption(field: Locator, label: string | RegExp) {
  await field.scrollIntoViewIfNeeded();
  await field.press("ArrowDown");
  await expect(field).toHaveAttribute("aria-expanded", "true");

  // 滚动可能移动浮层。按高亮项的名称选择，列表绕回起点就说明没有目标选项。
  const visited = new Set<string>();
  for (;;) {
    const id = await field.getAttribute("aria-activedescendant");
    if (!id || visited.has(id)) throw new Error(`下拉列表中没有找到「${label}」`);
    visited.add(id);
    const optionLabel = await field.page().locator(`[id="${id}"]`).getAttribute("aria-label");
    if (typeof label === "string" ? optionLabel === label : label.test(optionLabel ?? "")) break;
    await field.press("ArrowDown");
  }
  await field.press("Enter");
}

export async function selectModelSupplier(dialog: Locator, label: string) {
  const supplier = dialog.getByRole("combobox", { name: "供应商", exact: true });
  await selectHighlightedOption(supplier, label);
  const selectedValue = dialog.locator(".ant-select-content-has-value").and(dialog.getByTitle(label, { exact: true }));
  await expect(selectedValue).toBeVisible();
}
