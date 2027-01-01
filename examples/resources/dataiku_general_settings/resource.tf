# Only the fields named here are managed. Everything else in the instance's
# general settings keeps the value it has.
resource "dataiku_general_settings" "capacity" {
  settings_json = jsonencode({
    maxRunningActivities       = 10
    maxRunningActivitiesPerJob = 5

    limits = {
      attachmentBytes = { soft = 26214400, hard = 52428800 }
    }
  })
}

# A second one for a different concern. Two of these can share a
# configuration as long as no two name the same field.
resource "dataiku_general_settings" "session_policy" {
  settings_json = jsonencode({
    security = {
      sessionsMaxIdleTimeMinutes  = 60
      sessionsMaxTotalTimeMinutes = 720
      forceSingleSessionPerUser   = true
      apiKeysLifetimeDays         = 90
    }
  })
}

# Spark configurations and global tag categories are lists. A list is managed
# whole: an entry added in the DSS interface shows up as drift.
resource "dataiku_general_settings" "spark" {
  settings_json = jsonencode({
    sparkSettings = {
      executionConfigs = [
        {
          name        = "small"
          description = "Two gigabyte executors"
          conf = [
            { key = "spark.executor.memory", value = "2g" },
            { key = "spark.executor.cores", value = "1" },
          ]
        },
        {
          name        = "large"
          description = "Eight gigabyte executors"
          conf = [
            { key = "spark.executor.memory", value = "8g" },
            { key = "spark.executor.cores", value = "4" },
          ]
        },
      ]
    }
  })
}

resource "dataiku_general_settings" "tags" {
  settings_json = jsonencode({
    globalTagsCategories = [
      {
        name      = "Sensitivity"
        appliesTo = ["DATASET", "MANAGED_FOLDER"]
        globalTags = [
          { name = "Public", color = "#28a745" },
          { name = "Internal", color = "#ffc107" },
          { name = "Restricted", color = "#dc3545" },
        ]
      },
    ]
  })
}

# Options every code environment build uses, such as a private package index.
resource "dataiku_general_settings" "package_index" {
  settings_json = jsonencode({
    codeEnvs = {
      pipInstallExtraOptions = ["--index-url", "https://pypi.example.com/simple"]
    }
  })
}
