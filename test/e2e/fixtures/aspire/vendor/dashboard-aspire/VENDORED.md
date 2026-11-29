# Vendored: Diagrid.Aspire.Hosting.Dashboard

`Hosting.Dashboard/` is a copy of the Aspire hosting integration for the Dapr
Dev Dashboard, taken from:

- Repo: https://github.com/diagrid-labs/dashboard-aspire
- Commit: `feef0e3` (branch `dev-939-dashboard-contract`)

`TestAspireDiscovery` (`test/e2e/aspire_e2e_test.go`) uses it in the
`integration-container` and `integration-executable` variants. The fixed
integration isn't released yet, so the e2e AppHost references this copy as a
project. Replace it with a `PackageReference` to
`Diagrid.Aspire.Hosting.Dashboard` once that NuGet package is released, and
delete this folder.

The `.cs` files are unchanged. `Hosting.Dashboard.csproj` differs from the
source so it builds inside the fixture:

- targets `net10.0` only (the source also targets `net8.0` and `net9.0`);
- `Aspire.Hosting.AppHost` is `13.4.6`, the fixture AppHost SDK version (the
  source has `13.4.3`);
- no NuGet packaging: the readme, logo, package metadata and the
  `InternalsVisibleTo` for the source repo's test project are dropped.
