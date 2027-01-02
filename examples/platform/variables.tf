variable "dss_url" {
  description = "Base URL of the DSS instance, for example the dss_url output of a provisioning module."
  type        = string
}

variable "owner" {
  description = "DSS login that owns the projects created here."
  type        = string
  default     = "admin"
}

variable "python_interpreter" {
  description = "An interpreter the DSS host has. Ubuntu 24.04 ships 3.12 only, and DSS fails to build an environment for one that is missing."
  type        = string
  default     = "PYTHON312"
}

variable "build_code_envs" {
  description = "Whether the apply waits for DSS to install each environment's packages. Turn it off where the instance cannot reach a package index."
  type        = bool
  default     = true
}
