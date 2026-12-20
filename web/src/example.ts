// An example house, for looking around Eranos without a group of your own:
// three housemates and a month of bills, as in the README's screenshots. It's
// made through the API like any other group, so it's a real group, opened as
// Jay, and anything in it can be changed.
import { api, newKey, type Group, type NewExpense } from "./api";
import { today } from "./dates";

/** daysBefore is the day n days before date, both "YYYY-MM-DD". */
export function daysBefore(date: string, n: number): string {
  const [y = 0, m = 1, d = 1] = date.split("-").map(Number);
  return new Date(Date.UTC(y, m - 1, d - n)).toISOString().slice(0, 10);
}

/** makeExample makes the example house, and says who you are in it. */
export async function makeExample(now = today()): Promise<{ group: Group; me: string }> {
  const group = await api.createGroup("Example house", ["Jay", "Ali", "Mei"]);
  const id = (name: string) => {
    const member = group.members.find((m) => m.name === name);
    if (!member) {
      throw new Error(`the example house has no ${name}`);
    }
    return member.id;
  };
  const [jay, ali, mei] = [id("Jay"), id("Ali"), id("Mei")];

  const expenses: NewExpense[] = [
    {
      description: "Rent",
      amount: "2100.00",
      paidBy: mei,
      spentOn: daysBefore(now, 12),
      // Jay has the big room.
      split: {
        type: "shares",
        shares: [
          { member: jay, units: 2 },
          { member: ali, units: 1 },
          { member: mei, units: 1 },
        ],
      },
    },
    { description: "Electricity", amount: "182.40", paidBy: jay, spentOn: daysBefore(now, 9) },
    { description: "Wi-Fi", amount: "129.00", paidBy: ali, spentOn: daysBefore(now, 6) },
    { description: "Groceries at Jaya Grocer", amount: "86.50", paidBy: mei, spentOn: daysBefore(now, 2) },
  ];
  // One at a time, so that the activity lists them in the order they happened.
  for (const e of expenses) {
    await api.addExpense(group.id, e, newKey());
  }
  await api.addPayment(group.id, { from: ali, to: mei, amount: "500.00", paidOn: daysBefore(now, 1) }, newKey());
  return { group, me: jay };
}
