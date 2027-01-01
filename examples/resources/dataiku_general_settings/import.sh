# The id is the names of the fields to adopt, separated by commas. A name
# with a dot reaches inside an object.
terraform import dataiku_general_settings.capacity maxRunningActivities,maxRunningActivitiesPerJob,limits.attachmentBytes

# The import fills settings_json with what the instance holds in those
# fields. It is also the way to see the shape of a setting: change it in the
# DSS interface, import it, and read the state. Destroying an imported
# resource leaves the settings as they are.
