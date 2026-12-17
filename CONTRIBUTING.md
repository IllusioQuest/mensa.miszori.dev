# Contributing

Thank you for being here! Mensaplan Zürich is an app for students, and I build it around what
students need. I love feedback, and what's even better is when someone fixes something that
bothers a lot of people. If that could be you: go for it, I'm happy to help you get it merged.

## Feedback and ideas

You don't have to write code to help. Is a menu wrong, is something annoying, or is something
missing at lunch? [Open an issue](https://github.com/gmiszori/mensa.miszori.dev/issues/new) or
write to [mensa@miszori.dev](mailto:mensa@miszori.dev). Small things count too, in English or
German.

Found a security problem? Please report it privately, as described in [SECURITY.md](SECURITY.md).

## What you can work on

| | |
|---|---|
| **Canteen data, bug fixes, texts and docs** | Very welcome. Open a pull request right away. |
| **New features, and anything that changes how the app looks or behaves for its users** | Welcome too! Please open an issue first, so we agree on the idea before you spend time on it. Without one, the pull request might be rejected. |

Not sure where your change belongs? Just ask in an issue.

## Your first pull request

1. Fork the repository, clone your fork and create a branch.
2. Start the app with `go run .` and open http://localhost:8080 (see the
   [Quick start](README.md#quick-start)). [How it works](README.md#how-it-works) shows which
   directory does what.
3. Make your change. One topic per pull request is the easiest to review, and the fastest to merge.
4. Format the code and run the tests:
   ```bash
   gofmt -w . && go vet ./... && go test ./...
   ```
   If you changed the page's JavaScript or CSS, the [browser tests](README.md#quick-start) are
   worth running too. If you can't run them, that's fine: GitHub runs everything on your pull
   request.
5. Open the pull request against `main`. Say what was wrong or missing and how you checked your
   change. For anything visible, a screenshot helps a lot.

### The title

Your pull request becomes one commit on `main`, named after its title, and the release notes list
it. So the title follows [Conventional Commits](https://www.conventionalcommits.org/), and a check
makes sure it does:

```
fix(web): show the prices again after switching days
feat(catalog): add the canteen at Campus Irchel
docs: explain how to run the browser tests
```

The types are `feat`, `fix`, `docs`, `test`, `perf`, `refactor`, `style`, `build`, `ci`, `chore`
and `revert`. The commits on your branch can be named however you like.

### What happens next

The checks start once I've approved them for your pull request; GitHub asks me each time. Then I
review it, and may ask for changes. When everything is green, I merge it, and it goes live with the
next update of the site.

## Adding or fixing a canteen

This is a great first contribution, as it needs no programming. All canteens are in
[`internal/catalog/canteens.json`](internal/catalog/canteens.json).

A canteen of ETH has its number (`facility-id`) in ETH's menu API:

```json
{ "id": "polyterrasse", "name": "Mensa Polyterrasse", "campus": "zentrum", "address": "Leonhardstrasse 34, 8092 Zürich", "lat": 47.3762048, "lng": 8.5467367, "eth": 9 }
```

Any other canteen has its weekly menu pages on [app.food2050.ch](https://app.food2050.ch), one for
each meal, and its usual serving times:

```json
{ "id": "uzh-platte-14", "name": "Platte 14", "campus": "zentrum", "address": "Plattenstrasse 14/20, 8032 Zürich", "lat": 47.3740968, "lng": 8.5526502,
  "lunch": "11:00-13:30",
  "food2050": [ { "url": "https://app.food2050.ch/de/zfv/universitat-zurich~platte-14/platte-14/menu/week/mittagsverpflegung", "meal": "lunch" } ] }
```

Copy the address of the week's menu without anything after a `?`. Please keep the `id` of an
existing canteen: visitors' favourites are saved with it. This checks your entry and tells you what
is wrong with it:

```bash
go test ./internal/catalog
```

Then start the app and look whether the menus show up.

## Good to know

- **Two languages.** Every text on the site is in English and German. If you only speak one of
  them, say so in the pull request, and we'll find the other together.
- **Privacy.** The site has no accounts and no cookies, loads no scripts from others except
  Cloudflare's cookieless page-view count, and stores nothing personal. Please keep it that way.
- **Saved data.** Visitors' settings and the server's files outlive updates, so new code must read
  what old code wrote (see [Versions](README.md#versions)).
- **Tests.** A bug fix is best with a test that fails without it. Test what a visitor or a caller
  sees, rather than exact HTML or numbers that change with the list of canteens.
- **The live site.** Please try things out on your own copy, not on mensa.miszori.dev.

## Using AI

AI tools are fine; this project was written with their help too. You are responsible for what you
submit, though: understand every change, test it, and be able to explain it. It's nice if you
mention in the pull request that you used AI, but you don't have to.

## License

By contributing, you agree that your work is published under the [MIT license](LICENSE).
