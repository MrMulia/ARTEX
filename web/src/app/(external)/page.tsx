import { redirect } from "next/navigation";

import { t } from "@/i18n";

export default function Home() {
  redirect("/home");
  return <>{t("Coming Soon")}</>;
}
