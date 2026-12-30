import { t } from "@/i18n";

import packageJson from "../../package.json";

const currentYear = new Date().getFullYear();

export const APP_CONFIG = {
  name: "Antigent",
  version: packageJson.version,
  copyright: `© ${currentYear}, ARTEX.`,
  meta: {
    title: t("Antigent — Defensive Factory"),
    description: t("Know what matters, foresee the attack, keep the attacker busy"),
  },
};
