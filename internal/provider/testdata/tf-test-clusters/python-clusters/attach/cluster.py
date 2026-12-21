import time

from dataiku.cluster import Cluster


class MyCluster(Cluster):
    def __init__(self, cluster_id, cluster_name, config, plugin_config, global_settings):
        self.cluster_id = cluster_id
        self.cluster_name = cluster_name
        self.config = config
        self.plugin_config = plugin_config
        self.global_settings = global_settings

    def start(self):
        time.sleep(int(self.config.get("startSeconds") or 0))
        if self.config.get("failStart"):
            raise Exception("the test cluster was asked to fail on start")
        overrides = {
            "container": {
                "executionConfigsGenericOverrides": {
                    "kubeConfigPath": self.config.get("kubeConfigPath"),
                    "kubeCtlContext": self.config.get("context") or "context-" + self.cluster_id,
                }
            }
        }
        return [
            overrides,
            {
                "startedFor": self.cluster_id,
                "startedAs": self.cluster_name,
                "sawToken": bool(self.config.get("token")),
            },
        ]

    def stop(self, data):
        if self.config.get("failStop"):
            raise Exception("the test cluster was asked to fail on stop")
        # Dataiku's GKE plugin names the cluster it creates after the DSS
        # cluster, and looks for it under the name the DSS cluster has when
        # it is stopped.
        started_as = (data or {}).get("startedAs")
        if self.config.get("foundByName") and started_as != self.cluster_name:
            raise Exception("no cluster named %s, it was started as %s" % (self.cluster_name, started_as))
