## Description

Please provide a summary of the changes and the related issue/motivation.

## Type of Change

- [ ] Bug fix (non-breaking change which fixes an issue)
- [ ] New feature (non-breaking change which adds functionality)
- [ ] Breaking change (fix or feature that would cause existing functionality to not work as expected)
- [ ] Documentation update
- [ ] Code health / refactoring

## Checklist

- [ ] I have read the [CONTRIBUTING.md](CONTRIBUTING.md) guidelines
- [ ] I have added tests that prove my fix is effective or that my feature works
- [ ] All new and existing tests pass locally (`go test -v -race ./...`)
- [ ] `go vet ./...` and `gofmt -l .` report zero issues
- [ ] Any token, cache, or state writes maintain safety (`0600` files, `0700` dirs, `pkg/lock`, atomic `.tmp` + `os.Rename`)
