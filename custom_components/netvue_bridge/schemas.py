"""Schemas for the Netvue Bridge integration."""

from homeassistant.helpers.selector import TextSelector, TextSelectorConfig, TextSelectorType

PASSWORD = TextSelector(TextSelectorConfig(type=TextSelectorType.PASSWORD))
