// No barrel: import ApiError and the fetch helpers from "~/lib/api/client".
import { auth } from "./auth";
import { admin } from "./admin";
import { user } from "./user";
import { repos } from "./repos";
import { git } from "./git";
import { labels } from "./labels";
import { issues } from "./issues";
import { pulls } from "./pulls";
import { attachments } from "./attachments";

export const api = {
  auth,
  admin,
  user,
  repos,
  git,
  labels,
  issues,
  pulls,
  attachments,
};
