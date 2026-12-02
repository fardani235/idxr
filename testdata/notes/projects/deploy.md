# Deploy checklist

Steps for a production deploy of the billing service.

## Health check

The service exposes a health endpoint. The handler is small:

```go
func healthz(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	fmt.Fprintln(w, "ok")
}
```

## Rollback

Rollback is a redeploy of the previous image tag. Database migrations are
forward only, so a rollback never runs a down migration.

```
kubectl rollout undo deployment/billing
```
