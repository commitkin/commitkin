import click
from click.testing import CliRunner


@click.command()
def export():
    click.echo("Preparing", err=True)
    click.echo("Ready")


def transcript():
    result = CliRunner().invoke(export)
    return result.stdout.splitlines()
