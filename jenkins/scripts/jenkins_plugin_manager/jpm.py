#! /usr/bin/env python3
# adapted from https://middlewaretechnologies.in/2022/03/how-to-extract-plugin-version-compatibility-details-with-jenkins.html
import re
import sys
import requests
import click
import yaml
from bs4 import BeautifulSoup
from semver import Version as semver_version
from loguru import logger

# seconds to wait for plugins.jenkins.io / updates.jenkins.io (connect and read) before giving up
REQUEST_TIMEOUT = 30

def get_defaults(filename: str = 'roles/application/defaults/main.yaml') -> dict:
    logger.debug(f"reading file {filename}")
    with open(filename, 'r') as f:
        data = yaml.safe_load(f)
    return data or {}

def get_jenkins_version() -> str:
    defaults = get_defaults()
    image_name = defaults.get('config').get('images').get('jenkins')
    version = image_name.rsplit(':', maxsplit=2)[1].removesuffix('-lts@sha256')
    return version

def get_plugins(filename: str) -> dict:
    logger.debug(f"reading file {filename}")
    try:
        f = open(filename, 'r')
    except:
        logger.error(f"could not read {filename}")
        sys.exit(1)
    else:
        try:
            data = yaml.safe_load(f)
        finally:
            f.close()
    return data or {}

def update_plugins(plugins: dict, filename: str) -> None:
    logger.debug(f"writing file {filename}")
    try:
        f = open(filename, 'w')
    except:
        logger.error(f"could not write {filename}")
        sys.exit(1)
    else:
        try:
            version_only = {name: {'version': plugins[name]['version']} for name in sorted(plugins)}
            f.write(yaml.safe_dump(version_only, explicit_start=True, sort_keys=False))
        finally:
            f.close()

def _dep_name(row) -> str | None:
    # a dependency row links to the dependency's own page, e.g. /git-client/dependencies/
    link = row.find('a', href=True)
    if link and (found := re.fullmatch(r'/([A-Za-z0-9][\w.-]*)/dependencies/?', link['href'])):
        return found.group(1)
    return None

def get_deps(plugin: str, alldeps: bool, deps: dict | None = None) -> dict:
    # deps maps each processed plugin to its direct dependencies; pass the same dict
    # across calls to reuse it as a cache instead of fetching shared dependencies again
    # TODO: the dependency tables also carry a "Required Version" column; collecting it would allow
    # warning when the manifest pins a dependency older than a dependent plugin requires
    # (needs a comparator for Jenkins plugin versions such as 1458.1460.vd53b_087eeb_2c)
    if deps is None:
        deps = {}
    if plugin not in deps:
        # unprocessed plugin
        logger.debug(f"finding dependencies of {plugin}")
        dep_url = f"https://plugins.jenkins.io/{plugin}/dependencies"
        raw_dep_page = requests.get(dep_url, timeout=REQUEST_TIMEOUT).text
        dep_page = BeautifulSoup(raw_dep_page, 'html.parser')
        title = dep_page.find('title')
        if not title or title.get_text() == 'Plugin page not found':
            logger.error(f"plugin {plugin} not found")
            return deps
        if not (_depmarker := dep_page.find('h2', string='Dependencies')):
            # without this heading the page layout has changed and the parser below needs updating
            logger.error(f"no 'Dependencies' heading on {dep_url}: the page layout of plugins.jenkins.io has changed")
            sys.exit(1)
        # walk the "Dependencies" section only, up to the next h2 ("Dependent plugins")
        # every table must be recognized, and the section must hold at least one table or the
        # explicit "No dependencies found" marker; anything else means the layout has changed, and
        # carrying on would cache an empty dependency list and silently drop required plugins
        dep_names, label, recognized = [], 'Required', False  # an unlabelled first table means required
        for tag in _depmarker.find_all_next():
            match tag.name, label:
                case 'h2', _:
                    break  # reached "Dependent plugins"
                case 'h3', _:
                    # "Implied(what's this?)" carries a help link, so keep only the leading word
                    label = found.group(0) if (found := re.match(r'[A-Za-z]+', tag.get_text(strip=True))) else ''
                case 'div', _ if 'empty' in tag.get('class', []) and tag.get_text(strip=True) == 'No dependencies found':
                    recognized = True
                case 'table', 'Required' | 'Optional' | 'Implied':
                    names = [_dep_name(row) for row in tag.find_all('tr')[1:]]  # skip header
                    if not names or None in names:
                        logger.error(f"unrecognized '{label}' dependency table on {dep_url}: the page layout of plugins.jenkins.io has changed")
                        sys.exit(1)
                    recognized = True
                    # implied dependencies are detached core plugins Jenkins loads on behalf of
                    # plugins built against older cores, so they are needed just like required ones
                    if label != 'Optional' or alldeps:
                        dep_names += names
                case 'table', _:
                    logger.error(f"unexpected '{label}' dependency table on {dep_url}: the page layout of plugins.jenkins.io has changed")
                    sys.exit(1)
        if not recognized:
            logger.error(f"no recognized dependency markup on {dep_url}: the page layout of plugins.jenkins.io has changed")
            sys.exit(1)
        if dep_names:
            logger.debug(f"all dependencies: {', '.join(dep_names)}")
        else:
            logger.debug(f"plugin {plugin} has no dependencies")
        deps[plugin] = dep_names
        for dep in dep_names:
            get_deps(dep, alldeps, deps)
    return deps

def get_plugin_version(plugin: str, jenkins_version: str) -> dict:
    logger.debug(f"finding latest version of {plugin} compatible with {jenkins_version}")
    plugin_url = f"https://updates.jenkins.io/download/plugins/{plugin}"
    raw_plugin_page = requests.get(plugin_url, timeout=REQUEST_TIMEOUT).text
    plugin_page = BeautifulSoup(raw_plugin_page, 'html.parser')
    if plugin_page.find('title').get_text() == '404 Not Found':
        logger.error(f"plugin {plugin} not found") # TODO: get_plugin_version() should not be invoked for plugins not found by get_deps(); try a single bogus name to see
        return {}
    versions = plugin_page.find_all('a', attrs={"class":"version"})[1:] # the first is "latest"
    core_deps = [ d.get_text().split(' ')[-1] for d in plugin_page.find_all('div', attrs={"class":"core-dependency"}) ]
    padded_deps = [ d if semver_version.is_valid(d) else f"{d}.0" for d in core_deps ]
    compatible_versions = [ index for index, required_version in enumerate(padded_deps) if semver_version.parse(required_version) <= semver_version.parse(jenkins_version) ]
    if not compatible_versions:
        logger.warning(f"no version of {plugin} is compatible with {jenkins_version}")
        return {}
    newest_compatible_version = min(compatible_versions)
    version = versions[newest_compatible_version].get_text()
    return {'version': version}

@click.command()
@click.option("--debug", is_flag=True, default=False, help='print verbose debug messages')
@click.option("--allplugins", is_flag=True, default=False, help='update all plugins listed in the manifest')
@click.option("--nodeps", is_flag=True, default=False, help='do not resolve plugin dependencies recursively')
@click.option("--alldeps", is_flag=True, default=False, help='include optional dependencies')
@click.option("--update", is_flag=True, default=False, help='allow updates to listed plugins')
@click.option("--pretend", is_flag=True, default=False, help='do not modify plugin manifest')
@click.option("--jenkins-version", default=get_jenkins_version, show_default=True, help='the semantic version number of Jenkins')
@click.option("--manifest", help='name of the manifest file')
@click.argument('plugins', nargs=-1)
def main(manifest: str, jenkins_version: str, plugins: str, debug: bool, allplugins: bool, nodeps: bool, alldeps: bool, update: bool, pretend: bool) -> None:
    """PLUGINS is a whitespace-separated list of plugin names."""
    if not debug:
        logger.remove()
        logger.add(sys.stdout, level="INFO")
    if ( plugins or nodeps or not update ) and allplugins:
        logger.error("--allplugins is mutually exclusive with --nodeps or a list of plugins passed as arguments, but requires --update")
        sys.exit(1)
    if alldeps and nodeps:
        logger.error("--alldeps and --nodeps are mutually exclusive")
        sys.exit(1)
    if not manifest:
        logger.error("a manifest file name is required")
        sys.exit(1)
    listed_plugins = get_plugins(manifest)
    if allplugins:
        plugins = listed_plugins.keys()

    deps, new_plugins, latest, all_plugins = {}, {}, None, []
    for plugin in set(plugins):
        if nodeps:
            all_plugins = plugins
        else:
            deps = get_deps(plugin, alldeps, deps)
            all_deps = list(set(sum(deps.values(), [])))
            all_deps.insert(0, plugin)
            logger.debug(f"all dependencies for {', '.join(sorted(plugins))}: {', '.join(sorted(all_deps))}")
            all_plugins.extend(all_deps)
    all_plugins = sorted(list(set(all_plugins)))
    for plugin in all_plugins:
        if plugin in listed_plugins:
            # already listed
            if not update:
                # leave it alone
                logger.debug(f"plugin {plugin} already listed and updates are disabled")
                continue
        # include its latest compatible version
        if ( latest := get_plugin_version(plugin, jenkins_version) ) != listed_plugins.get(plugin) and latest:
            new_plugins.update({plugin: latest})

    if not new_plugins and latest:
            # nothing to do
            logger.info(f"deps already listed for {', '.join(plugins)}")
            return
    listed_plugins.update(new_plugins)
    if new_plugins:
        logger.info("new: " + ', '.join([f"{item[0]}:{item[1]['version']}" for item in new_plugins.items()]))
    if pretend:
        return
    update_plugins(listed_plugins, manifest)

if __name__ == "__main__":
    main()
