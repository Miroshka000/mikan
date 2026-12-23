package cli

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/jsonedit"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// gitSource is the repository and the commit the project is at.
func (a *App) gitSource(ctx context.Context, dir string) (*manifest.Source, error) {
	commit, err := a.Tool(ctx, dir, nil, "git", "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	remote, err := a.Tool(ctx, dir, nil, "git", "remote", "get-url", "origin")
	if err != nil {
		return nil, err
	}
	repo, ok := repoOf(strings.TrimSpace(remote))
	if !ok {
		// The address stays out of the message: it may have a token in it.
		return nil, errors.New("the remote origin of git is no address of a repository on a server")
	}
	return &manifest.Source{Repo: repo, Commit: strings.TrimSpace(commit)}, nil
}

// repoOf is source.repo of a remote of git, such as github.com/acme/hello, without the user, the
// password and the port of the address.
func repoOf(remote string) (string, bool) {
	var host, path string
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil {
			return "", false
		}
		host, path = u.Hostname(), u.Path
	} else { // [user@]host:path of scp; one letter before the colon is a drive of Windows
		var ok bool
		host, path, ok = strings.Cut(remote, ":")
		if !ok {
			return "", false
		}
		host = host[strings.LastIndex(host, "@")+1:]
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if len(host) < 2 || path == "" {
		return "", false
	}
	return strings.ToLower(host) + "/" + path, true
}

// withSource writes into raw where the build comes from. Outside of git an addon goes without a
// source, but not with the one of another build.
func (k *packing) withSource(ctx context.Context, raw []byte) ([]byte, error) {
	source, err := k.gitSource(ctx, k.p.dir)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		if k.p.manifest.Source != nil {
			return nil, errors.Join(errors.New("cannot tell the commit for source of "+manifestFile+": pack in the repository, or take source out"), err)
		}
		k.warn("%s goes without source, which the consent window shows: %v", manifestFile, err)
		return raw, nil
	}
	if k.p.manifest.Source == nil {
		value, err := jsonText(source)
		if err != nil {
			return nil, err
		}
		return jsonedit.Add(raw, "source", value)
	}
	if raw, err = replaceText(raw, "/source/repo", source.Repo); err != nil {
		return nil, err
	}
	return replaceText(raw, "/source/commit", source.Commit)
}

// warnUncommitted says that the image has more than its commit. The files pack and sign write are
// no part of that.
func (k *packing) warnUncommitted(ctx context.Context) {
	args := []string{"status", "--porcelain", "--", "."}
	for _, name := range []string{manifestFile, manifestFile + signatureSuffix, bundleFile} {
		args = append(args, ":(exclude)"+name)
	}
	if changes, err := k.Tool(ctx, k.p.dir, nil, "git", args...); err == nil && strings.TrimSpace(changes) != "" {
		k.warn("the project has changes git has no commit of: the image is not what source.commit names")
	}
}
