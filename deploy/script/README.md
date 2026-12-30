# Backend CD

`deploy.yaml` separates compile/compress (matrix concurrency 4), image
packaging/publishing (matrix concurrency 2), and serial production SSH
deployment. Publish jobs start only after all selected compile jobs succeed;
deployment starts only after all selected images are published. The tar
artifacts preserve executable permissions and expire after seven days.

Main pushes serialize active production deployments. A release plans from the
last successful workflow revision rather than the push event's `before` SHA,
so changes in canceled waiting runs are included. Missing baseline, divergent
history, partial deployment, or a full rerun causes all services to reconcile.
The existing service-directory and common-package selection policy is retained;
cross-service package dependencies outside `common/` require explicit attention.

If a deploy fails, rerun all jobs on the newest main workflow run (not an older
revision). Failed-job-only reruns may reuse the earlier plan and artifacts;
if an artifact has expired, rerun all jobs. A partially deployed run is not
considered a successful baseline.

A PR changing the pipeline or planner builds all eight Docker contexts without
registry credentials, pushes, or SSH. Compare main run timings for compile,
publish and deploy after rollout; artifact transfer adds some overhead, and
ACR latency is still variable.
