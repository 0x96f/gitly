// Web-only. Instance branding comes from the web server env, not the backend.

/** Instance branding from the web server env (GITLY_INSTANCE_NAME and GITLY_INSTANCE_DESCRIPTION). */
export interface InstanceInfo {
  name: string;
  description: string;
}
