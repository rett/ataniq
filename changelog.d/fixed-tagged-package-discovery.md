- `make test-canary`, `make test-ownerchannel` and `make test-devlaunch` stop
  before testing if a scan or package list command fails, even after printing
  partial results. A scan with no matches still selects `./tests/`.
